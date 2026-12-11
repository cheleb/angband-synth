package api

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Tokens are angband-api's own (decision 7): who the user is (their id) and until when, signed with Ed25519. Not a
// JWT: one algorithm, fixed, so there is no header to trust and nothing to negotiate. The form is
// "ang1.<payload>.<signature>", both base64url without padding; the signature covers "ang1.<payload>".
type Tokens struct {
	key ed25519.PrivateKey
	now func() time.Time
}

const tokenPrefix = "ang1."

// b64 decodes strictly: with the lenient decoder, a signature's last character can change in its unused bits and
// still decode to the same bytes, so one token would have several spellings.
var b64 = base64.RawURLEncoding.Strict()

// Claims are what a token says.
type Claims struct {
	Subject  string `json:"sub"` // the user's id
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// ErrToken is any token that isn't valid now: malformed, not signed by this key, or expired. Callers say
// "unauthenticated" and nothing more.
var ErrToken = errors.New("invalid token")

// NewTokens signs with key.
func NewTokens(key ed25519.PrivateKey) *Tokens { return &Tokens{key: key, now: time.Now} }

// LoadKey reads an Ed25519 private key, PEM-encoded PKCS #8 (as cert-manager writes tls.key for an Ed25519
// certificate, or `openssl genpkey -algorithm ed25519`).
func LoadKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("%s: want a PEM PRIVATE KEY (PKCS #8)", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	ek, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: want an Ed25519 key, not %T", path, k)
	}
	return ek, nil
}

// Issue makes a token for a user, valid for ttl.
func (t *Tokens) Issue(userID string, ttl time.Duration) (string, time.Time) {
	now := t.now()
	exp := now.Add(ttl).Truncate(time.Second)
	payload, _ := json.Marshal(Claims{Subject: userID, IssuedAt: now.Unix(), Expires: exp.Unix()})
	signed := tokenPrefix + base64.RawURLEncoding.EncodeToString(payload)
	sig := ed25519.Sign(t.key, []byte(signed))
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig), exp
}

// Verify checks a token's signature and expiry, and returns what it says.
func (t *Tokens) Verify(tok string) (Claims, error) {
	rest, ok := strings.CutPrefix(tok, tokenPrefix)
	if !ok {
		return Claims{}, ErrToken
	}
	p64, s64, ok := strings.Cut(rest, ".")
	if !ok {
		return Claims{}, ErrToken
	}
	sig, err := b64.DecodeString(s64)
	if err != nil || !ed25519.Verify(t.key.Public().(ed25519.PublicKey), []byte(tokenPrefix+p64), sig) {
		return Claims{}, ErrToken
	}
	payload, err := b64.DecodeString(p64)
	if err != nil {
		return Claims{}, ErrToken
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil || c.Subject == "" {
		return Claims{}, ErrToken
	}
	if !t.now().Before(time.Unix(c.Expires, 0)) {
		return Claims{}, ErrToken
	}
	return c, nil
}
