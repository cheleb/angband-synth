package store

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TokenSource returns a fresh Kubernetes ServiceAccount token for the audience (angband-authz: the TokenRequest API).
type TokenSource func(ctx context.Context, audience string) (string, error)

// Client signs with Transit keys (angband-authz), or writes KV values it can't read back (angband-api, kv.go), logged
// in through the store's Kubernetes auth method. Its store token is cached
// until shortly before it expires, and renewed by logging in again (also once after a 403: a revoked token).
type Client struct {
	Addr     string       // https://openbao.openbao.svc:8200
	Mount    string       // the engine's mount: Transit's, "transit", or KV's, "angband"
	Role     string       // the Kubernetes auth role, angband-<env>-authz or -api
	Audience string       // the ServiceAccount token's audience the role expects, "openbao"
	JWT      TokenSource  // our ServiceAccount token
	HTTP     *http.Client // trusting the store CA
	Now      func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
	pubs    map[string]*rsa.PublicKey // "<key>@<version>" → public key
}

// ErrForbidden is a 403 from the store: the role or policy doesn't allow it (or the key doesn't exist).
var ErrForbidden = errors.New("store: permission denied")

// ErrNotFound is a 404 from the store: nothing at that path.
var ErrNotFound = errors.New("store: not found")

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// call sends one request; the body (if any) is JSON. Errors never include the store token or a request body.
func (c *Client) call(ctx context.Context, method, path, token string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.Addr, "/")+"/v1/"+path, r)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("store %s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	switch {
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w: %s", ErrForbidden, path)
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, path)
	case resp.StatusCode >= 300:
		var e struct {
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("store %s: HTTP %d: %.200s", path, resp.StatusCode, strings.Join(e.Errors, "; "))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("store %s: malformed response", path)
		}
	}
	return nil
}

// login returns a valid store token, logging in when needed.
func (c *Client) login(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.token != "" && c.now().Before(c.expires) {
		return c.token, nil
	}
	jwt, err := c.JWT(ctx, c.Audience)
	if err != nil {
		return "", fmt.Errorf("store login: service account token: %w", err)
	}
	var out struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int    `json:"lease_duration"`
		} `json:"auth"`
	}
	if err := c.call(ctx, http.MethodPost, "auth/kubernetes/login", "", map[string]string{"role": c.Role, "jwt": jwt}, &out); err != nil {
		return "", err
	}
	if out.Auth.ClientToken == "" {
		return "", errors.New("store login: no token in the response")
	}
	ttl := time.Duration(out.Auth.LeaseDuration) * time.Second
	// Renew before it expires. Round(0): by the wall clock, since the monotonic one stops while the machine sleeps.
	c.token, c.expires = out.Auth.ClientToken, c.now().Add(ttl*4/5).Round(0)
	return c.token, nil
}

// withLogin runs f with a store token; after a 403 it logs in again once (the token may have been revoked).
func (c *Client) withLogin(ctx context.Context, f func(token string) error) error {
	tok, err := c.login(ctx, false)
	if err != nil {
		return err
	}
	if err = f(tok); errors.Is(err, ErrForbidden) {
		if tok, err = c.login(ctx, true); err != nil {
			return err
		}
		err = f(tok)
	}
	return err
}

// SignPKCS1v15SHA256 signs input with the newest version of a Transit RSA key (RSASSA-PKCS1-v1_5, SHA-256: what
// RS256 JWTs need). It returns the raw signature and the key version that made it.
func (c *Client) SignPKCS1v15SHA256(ctx context.Context, key string, input []byte) (sig []byte, version int, err error) {
	var out struct {
		Data struct {
			Signature string `json:"signature"`
		} `json:"data"`
	}
	err = c.withLogin(ctx, func(tok string) error {
		return c.call(ctx, http.MethodPost, c.Mount+"/sign/"+key+"/sha2-256", tok,
			map[string]string{"input": base64.StdEncoding.EncodeToString(input), "signature_algorithm": "pkcs1v15"}, &out)
	})
	if err != nil {
		return nil, 0, err
	}
	// "vault:v<version>:<base64>"
	parts := strings.SplitN(out.Data.Signature, ":", 3)
	if len(parts) != 3 || parts[0] != "vault" || !strings.HasPrefix(parts[1], "v") {
		return nil, 0, errors.New("store sign: unexpected signature format")
	}
	version, err = strconv.Atoi(parts[1][1:])
	if err != nil {
		return nil, 0, errors.New("store sign: unexpected key version")
	}
	sig, err = base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, 0, errors.New("store sign: signature not base64")
	}
	return sig, version, nil
}

// PublicKey returns the public half of one version of a Transit RSA key (cached: a version never changes).
func (c *Client) PublicKey(ctx context.Context, key string, version int) (*rsa.PublicKey, error) {
	id := key + "@" + strconv.Itoa(version)
	c.mu.Lock()
	if p := c.pubs[id]; p != nil {
		c.mu.Unlock()
		return p, nil
	}
	c.mu.Unlock()
	var out struct {
		Data struct {
			Keys map[string]struct {
				PublicKey string `json:"public_key"`
			} `json:"keys"`
		} `json:"data"`
	}
	if err := c.withLogin(ctx, func(tok string) error {
		return c.call(ctx, http.MethodGet, c.Mount+"/keys/"+key, tok, nil, &out)
	}); err != nil {
		return nil, err
	}
	blk, _ := pem.Decode([]byte(out.Data.Keys[strconv.Itoa(version)].PublicKey))
	if blk == nil {
		return nil, fmt.Errorf("store: key %s has no public key for version %d", key, version)
	}
	pub, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("store: key %s v%d: %w", key, version, err)
	}
	rp, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("store: key %s is not RSA", key)
	}
	c.mu.Lock()
	if c.pubs == nil {
		c.pubs = map[string]*rsa.PublicKey{}
	}
	c.pubs[id] = rp
	c.mu.Unlock()
	return rp, nil
}
