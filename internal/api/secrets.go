package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/store"
)

// A user's personal secrets (plans/phase-8-api-and-web.md, decision 22, step 6b): their own values of the catalog's
// scope: user secrets. They go in and never come out: the API's store policy (scripts/store.sh setup) lets it write
// and delete them and read when they were written, not what they hold. Whose they are is the token's user, always.

// maxSecret bounds a value: more than any token or key.
const maxSecret = 16 << 10

// SecretStore is where the personal secrets go: the store's KV engine (store.Client).
type SecretStore interface {
	PutKV(ctx context.Context, path, value string) (time.Time, error)
	KVUpdated(ctx context.Context, path string) (time.Time, error)
	DeleteKV(ctx context.Context, path string) error
	// GetKV reads one value: the API's own, the OAuth app's client secret. The store refuses it a user's.
	GetKV(ctx context.Context, path string) (string, error)
}

// StoreConfig is the secret store as the chart describes it. The files are read when they're needed, not at start:
// the API runs, and answers everything else, before an admin has set its store access up.
type StoreConfig struct {
	Addr, Mount, Role, Audience string
	CAFile                      string // the store CA (trust-manager's)
	TokenFile                   string // our ServiceAccount token for Audience, renewed by the kubelet
}

type lazyStore struct {
	c  *store.Client
	ca string

	mu  sync.Mutex
	pem string
	rt  *http.Transport
}

// NewSecretStore is the store in c.
func NewSecretStore(c StoreConfig) SecretStore { return newStoreClient(c) }

// NewKeyKeeper is the store's Transit engine, at mount, as angband-api's role (step 14e): it imports new keys, and
// deletes them.
func NewKeyKeeper(c StoreConfig, mount string) KeyKeeper {
	c.Mount = mount
	return newStoreClient(c)
}

func newStoreClient(c StoreConfig) *store.Client {
	l := &lazyStore{ca: c.CAFile}
	l.c = &store.Client{Addr: c.Addr, Mount: c.Mount, Role: c.Role, Audience: c.Audience,
		HTTP: &http.Client{Timeout: 10 * time.Second, Transport: l},
		JWT: func(context.Context, string) (string, error) {
			b, err := os.ReadFile(c.TokenFile)
			return strings.TrimSpace(string(b)), err
		}}
	return l.c
}

// RoundTrip trusts the store CA's file as it is now: it may appear, or change, while the API runs.
func (l *lazyStore) RoundTrip(r *http.Request) (*http.Response, error) {
	b, err := os.ReadFile(l.ca)
	if err != nil {
		return nil, fmt.Errorf("store CA: %w", err)
	}
	l.mu.Lock()
	if l.rt == nil || string(b) != l.pem {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(b) {
			l.mu.Unlock()
			return nil, fmt.Errorf("store CA %s: no certificate", l.ca)
		}
		if l.rt != nil {
			l.rt.CloseIdleConnections()
		}
		l.pem, l.rt = string(b), &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}, IdleConnTimeout: time.Minute}
	}
	rt := l.rt
	l.mu.Unlock()
	return rt.RoundTrip(r)
}

// secretPath is where the caller's own value of a personal secret is, if this environment has such a secret.
func (s *Server) secretPath(ctx context.Context, name string) (string, error) {
	c := s.Config.Get()
	if s.Secrets == nil || !slices.Contains(c.PersonalSecrets, name) {
		have := "it has none"
		if s.Secrets != nil && len(c.PersonalSecrets) > 0 {
			have = "it has " + strings.Join(c.PersonalSecrets, ", ")
		}
		return "", &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "no such personal secret here: " + have}
	}
	return s.SecretsPath + "/" + sessionOf(ctx).user.ID + "/" + name, nil
}

// storeFailed is the store's error as the API answers it: ours to look into, not the caller's.
func (s *Server) storeFailed(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.Log.Error("secret store", "op", op, "user", sessionOf(ctx).user.ID, "err", err)
	return &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "the secret store doesn't answer angband-api: try again, or tell an admin"}
}

// ListSecrets is the personal secrets this environment knows, and when the caller stored theirs.
func (s *Server) ListSecrets(ctx context.Context, _ gen.ListSecretsRequestObject) (gen.ListSecretsResponseObject, error) {
	out := gen.ListSecrets200JSONResponse{Secrets: []gen.PersonalSecret{}}
	if s.Secrets == nil {
		return out, nil
	}
	for _, n := range slices.Sorted(slices.Values(s.Config.Get().PersonalSecrets)) {
		p, err := s.secretPath(ctx, n)
		if err != nil {
			return nil, err
		}
		x := gen.PersonalSecret{Name: n}
		switch at, err := s.Secrets.KVUpdated(ctx, p); {
		case err == nil:
			x.UpdatedAt = new(at.UTC())
		case !errors.Is(err, store.ErrNotFound):
			return nil, s.storeFailed(ctx, "list", err)
		}
		out.Secrets = append(out.Secrets, x)
	}
	return out, nil
}

// PutSecret stores the caller's own value of a personal secret.
func (s *Server) PutSecret(ctx context.Context, req gen.PutSecretRequestObject) (gen.PutSecretResponseObject, error) {
	p, err := s.secretPath(ctx, req.Secret)
	if err != nil {
		return nil, err
	}
	if req.Body == nil || strings.TrimSpace(req.Body.Value) == "" {
		return nil, invalid("value: it's empty")
	}
	if len(req.Body.Value) > maxSecret {
		return nil, invalid("value: more than %d bytes", maxSecret)
	}
	at, err := s.Secrets.PutKV(ctx, p, req.Body.Value)
	if err != nil {
		return nil, s.storeFailed(ctx, "put", err)
	}
	s.Log.Info("personal secret stored", "user", sessionOf(ctx).user.ID, "secret", req.Secret)
	return gen.PutSecret200JSONResponse{Name: req.Secret, UpdatedAt: new(at.UTC())}, nil
}

// DeleteSecret removes the caller's own value of a personal secret, and every older version of it.
func (s *Server) DeleteSecret(ctx context.Context, req gen.DeleteSecretRequestObject) (gen.DeleteSecretResponseObject, error) {
	p, err := s.secretPath(ctx, req.Secret)
	if err != nil {
		return nil, err
	}
	if err := s.Secrets.DeleteKV(ctx, p); err != nil {
		return nil, s.storeFailed(ctx, "delete", err)
	}
	s.Log.Info("personal secret deleted", "user", sessionOf(ctx).user.ID, "secret", req.Secret)
	return gen.DeleteSecret204Response{}, nil
}
