// Package api is angband-api (plans/phase-8-api-and-web.md): the HTTP API in front of the factory, described by
// api/openapi.yaml. It knows who a caller is (GitHub login, its own tokens), and acts in Kubernetes as that user
// (impersonation), so Kubernetes' RBAC, admission policies and per-user namespaces stay the boundary.
package api

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"sigs.k8s.io/yaml"
)

// Config is angband-api's configuration, a file the chart renders (a ConfigMap). It is read again while the API runs.
// The users aren't in it: they're the cluster's User objects (internal/userdir).
type Config struct {
	GitHub GitHub `json:"github"`
	// TokenTTL is how long a token lasts (a Go duration). Default 12h.
	TokenTTL string `json:"tokenTTL,omitempty"`
	// MinClientVersions: client name (the Angband-Client header's) → the oldest version accepted.
	MinClientVersions map[string]string `json:"minClientVersions,omitempty"`
	// PersonalSecrets are the catalog's secrets of scope user (each user's own value), as the chart knows them.
	PersonalSecrets []string `json:"personalSecrets,omitempty"`
	// Signup: whether a GitHub account that isn't a user may ask to join (decision 21).
	Signup Signup `json:"signup,omitempty"`
}

// Signup is asking to join.
type Signup struct {
	Enabled bool `json:"enabled,omitempty"`
	// MaxPending bounds the users waiting for an admin. Default 50.
	MaxPending int `json:"maxPending,omitempty"`
}

// GitHub is the OAuth app the API logs users in with. Its URLs change only for tests (a fake GitHub).
type GitHub struct {
	ClientID string `json:"clientId"`
	URL      string `json:"url,omitempty"`    // default https://github.com
	APIURL   string `json:"apiUrl,omitempty"` // default https://api.github.com
}

// ParseConfig reads and checks a configuration.
func ParseConfig(b []byte) (*Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict(b, &c); err != nil {
		return nil, fmt.Errorf("angband-api config: %w", err)
	}
	if c.GitHub.ClientID == "" {
		return nil, fmt.Errorf("angband-api config: github.clientId is required")
	}
	if c.GitHub.URL == "" {
		c.GitHub.URL = "https://github.com"
	}
	if c.GitHub.APIURL == "" {
		c.GitHub.APIURL = "https://api.github.com"
	}
	c.GitHub.URL = strings.TrimRight(c.GitHub.URL, "/")
	c.GitHub.APIURL = strings.TrimRight(c.GitHub.APIURL, "/")
	if _, err := c.tokenTTL(); err != nil {
		return nil, err
	}
	if c.Signup.MaxPending < 0 {
		return nil, fmt.Errorf("angband-api config: signup.maxPending: %d", c.Signup.MaxPending)
	}
	for name, v := range c.MinClientVersions {
		if _, ok := parseVersion(v); !ok {
			return nil, fmt.Errorf("angband-api config: minClientVersions.%s: %q is not a version (1.2.3)", name, v)
		}
	}
	return &c, nil
}

func (c *Config) maxPending() int {
	if c.Signup.MaxPending == 0 {
		return 50
	}
	return c.Signup.MaxPending
}

func (c *Config) tokenTTL() (time.Duration, error) {
	if c.TokenTTL == "" {
		return 12 * time.Hour, nil
	}
	d, err := time.ParseDuration(c.TokenTTL)
	if err != nil || d < time.Minute {
		return 0, fmt.Errorf("angband-api config: tokenTTL %q: want a duration of at least 1m", c.TokenTTL)
	}
	return d, nil
}

// ConfigFile is the configuration, read from a file and read again when it changes (a ConfigMap's update).
type ConfigFile struct {
	path string
	cur  atomic.Pointer[Config]
	raw  []byte
	log  *slog.Logger
}

// LoadConfigFile reads the file once; it must be valid.
func LoadConfigFile(path string, log *slog.Logger) (*ConfigFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := ParseConfig(b)
	if err != nil {
		return nil, err
	}
	f := &ConfigFile{path: path, raw: b, log: log}
	f.cur.Store(c)
	return f, nil
}

// Get is the current configuration.
func (f *ConfigFile) Get() *Config { return f.cur.Load() }

// Watch reads the file again every interval until ctx ends. A file that no longer parses is logged and ignored: the
// last good configuration stays.
func (f *ConfigFile) Watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.reload()
		}
	}
}

func (f *ConfigFile) reload() {
	b, err := os.ReadFile(f.path)
	if err != nil {
		f.log.Error("config: read", "path", f.path, "err", err)
		return
	}
	if bytes.Equal(b, f.raw) {
		return
	}
	c, err := ParseConfig(b)
	if err != nil {
		f.log.Error("config: keeping the last good one", "err", err)
		return
	}
	f.raw = b
	f.cur.Store(c)
	f.log.Info("config: reloaded")
}

// StaticConfig is a configuration that never changes (tests).
func StaticConfig(c *Config) *ConfigFile {
	f := &ConfigFile{}
	f.cur.Store(c)
	return f
}
