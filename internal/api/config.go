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
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"sigs.k8s.io/yaml"
)

// Config is angband-api's configuration, a file the chart renders (a ConfigMap). It is read again while the API
// runs: a user removed from it is refused at their next call, whatever their token says (decision 7).
type Config struct {
	// Users are the chart's users[] (plans/phase-7g-users.md, decision 1), with their GitHub account's numeric id.
	Users  []User `json:"users"`
	GitHub GitHub `json:"github"`
	// TokenTTL is how long a token lasts (a Go duration). Default 12h.
	TokenTTL string `json:"tokenTTL,omitempty"`
	// MinClientVersions: client name (the Angband-Client header's) → the oldest version accepted.
	MinClientVersions map[string]string `json:"minClientVersions,omitempty"`
	// PersonalSecrets are the catalog's secrets of scope user (each user's own value), as the chart knows them.
	PersonalSecrets []string `json:"personalSecrets,omitempty"`
}

// User is one user: who GitHub says they are, and who Kubernetes knows them as.
type User struct {
	ID string `json:"id"`
	// GitHub is the handle, for people; GitHubID, the account's number, is what a login is matched on (decision 8):
	// a handle can be renamed, then taken by someone else.
	GitHub   string `json:"github"`
	GitHubID int64  `json:"githubId"`
	Kube     Kube   `json:"kube"`
}

// Kube is who Kubernetes authenticates the user as: exactly one of a user and a group (the RoleBindings' subject).
type Kube struct {
	User  string `json:"user,omitempty"`
	Group string `json:"group,omitempty"`
}

// GitHub is the OAuth app the API logs users in with. Its URLs change only for tests (a fake GitHub).
type GitHub struct {
	ClientID string `json:"clientId"`
	URL      string `json:"url,omitempty"`    // default https://github.com
	APIURL   string `json:"apiUrl,omitempty"` // default https://api.github.com
}

var userID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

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
	for name, v := range c.MinClientVersions {
		if _, ok := parseVersion(v); !ok {
			return nil, fmt.Errorf("angband-api config: minClientVersions.%s: %q is not a version (1.2.3)", name, v)
		}
	}
	ids, gids := map[string]bool{}, map[int64]bool{}
	for i, u := range c.Users {
		switch {
		case !userID.MatchString(u.ID):
			return nil, fmt.Errorf("angband-api config: users[%d].id %q: want a lowercase UUID", i, u.ID)
		case ids[u.ID]:
			return nil, fmt.Errorf("angband-api config: users[%d].id %s: twice", i, u.ID)
		case u.GitHubID <= 0:
			return nil, fmt.Errorf("angband-api config: users[%d] (%s): no githubId (the account's number: gh api users/<handle> --jq .id)", i, u.ID)
		case gids[u.GitHubID]:
			return nil, fmt.Errorf("angband-api config: users[%d] (%s): githubId %d is another user's", i, u.ID, u.GitHubID)
		case (u.Kube.User == "") == (u.Kube.Group == ""):
			return nil, fmt.Errorf("angband-api config: users[%d] (%s): kube needs exactly one of user and group", i, u.ID)
		}
		ids[u.ID], gids[u.GitHubID] = true, true
	}
	return &c, nil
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

// UserByID and UserByGitHubID find a user; nil if there is none.
func (c *Config) UserByID(id string) *User {
	for i := range c.Users {
		if c.Users[i].ID == id {
			return &c.Users[i]
		}
	}
	return nil
}

func (c *Config) UserByGitHubID(id int64) *User {
	for i := range c.Users {
		if c.Users[i].GitHubID == id {
			return &c.Users[i]
		}
	}
	return nil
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
	f.log.Info("config: reloaded", "users", len(c.Users))
}

// StaticConfig is a configuration that never changes (tests).
func StaticConfig(c *Config) *ConfigFile {
	f := &ConfigFile{}
	f.cur.Store(c)
	return f
}
