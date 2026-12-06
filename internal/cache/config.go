// Package cache is angband-cache: a generic HTTP caching reverse proxy for public artifact repositories (Maven
// Central first), behind the egress gateway, with an admin API to browse and wipe it (plans/phase-7f-artifact-cache.md).
//
// The gateway routes a cached host's requests here, over plain HTTP, with the original Host. A miss is fetched from
// https://<host><path>, dialed through the gateway's pass-through listener: the gateway stays the only exit.
package cache

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// Config is the cache's configuration file (JSON, the chart's ConfigMap).
type Config struct {
	// Hosts are the hosts served, by name. A request for any other host is refused.
	Hosts map[string]HostConfig `json:"hosts"`
	// NotFoundTTL is how long a 404 is kept (default 10m): build tools probe several paths per artifact.
	NotFoundTTL Duration `json:"notFoundTTL"`
	// MaxBytes bounds the cache's size on disk; the least recently used entries go first (default 16 GiB).
	MaxBytes int64 `json:"maxBytes"`
	// MaxObjectBytes bounds one artifact (default 1 GiB): a larger one is refused, not cached.
	MaxObjectBytes int64 `json:"maxObjectBytes"`
}

// HostConfig holds one host's expiry rules. Rules nil means DefaultRules; an empty list means none (all forever).
type HostConfig struct {
	Rules []Rule `json:"rules"`
}

// Rule gives a TTL to the paths its regular expression matches. The first matching rule wins; a path no rule
// matches never expires (released artifacts are immutable).
type Rule struct {
	Path string   `json:"path"`
	TTL  Duration `json:"ttl"`

	re *regexp.Regexp
}

// DefaultRules suit Maven and Ivy repositories: metadata, snapshots and directory listings change; the rest doesn't.
var DefaultRules = []Rule{
	{Path: `(^|/)maven-metadata[^/]*\.xml(\.(md5|sha1|sha256|sha512|asc))?$`, TTL: Duration(10 * time.Minute)},
	{Path: `-SNAPSHOT/`, TTL: Duration(10 * time.Minute)},
	{Path: `/$`, TTL: Duration(10 * time.Minute)},
}

const (
	defaultNotFoundTTL    = 10 * time.Minute
	defaultMaxBytes       = 16 << 30
	defaultMaxObjectBytes = 1 << 30
)

// Duration is a time.Duration written as a string ("10m") in JSON.
type Duration time.Duration

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a duration is a string such as \"10m\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	if v < 0 {
		return fmt.Errorf("negative duration %q", s)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// LoadConfig reads and checks a configuration file.
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseConfig(b)
}

// ParseConfig checks a configuration and fills in its defaults. Unknown fields are refused: a typo must not pass.
func ParseConfig(b []byte) (*Config, error) {
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("cache config: %w", err)
	}
	if len(c.Hosts) == 0 {
		return nil, fmt.Errorf("cache config: no hosts")
	}
	if c.NotFoundTTL == 0 {
		c.NotFoundTTL = Duration(defaultNotFoundTTL)
	}
	if c.MaxBytes == 0 {
		c.MaxBytes = defaultMaxBytes
	}
	if c.MaxObjectBytes == 0 {
		c.MaxObjectBytes = defaultMaxObjectBytes
	}
	if c.MaxBytes < 0 || c.MaxObjectBytes < 0 || c.MaxObjectBytes > c.MaxBytes {
		return nil, fmt.Errorf("cache config: maxObjectBytes (%d) must be positive and at most maxBytes (%d)", c.MaxObjectBytes, c.MaxBytes)
	}
	hosts := map[string]HostConfig{}
	for name, h := range c.Hosts {
		n := strings.ToLower(name)
		if n == "" || strings.ContainsAny(n, ":/ ") {
			return nil, fmt.Errorf("cache config: host %q: a bare host name, without port or path", name)
		}
		if h.Rules == nil {
			h.Rules = DefaultRules
		}
		rules := make([]Rule, len(h.Rules))
		for i, r := range h.Rules {
			re, err := regexp.Compile(r.Path)
			if err != nil {
				return nil, fmt.Errorf("cache config: host %s, rule %d: %w", name, i+1, err)
			}
			r.re = re
			rules[i] = r
		}
		h.Rules = rules
		hosts[n] = h
	}
	c.Hosts = hosts
	return &c, nil
}

// ttl is how long a 200 for path on this host is fresh; 0 means forever.
func (h HostConfig) ttl(path string) time.Duration {
	for _, r := range h.Rules {
		if r.re.MatchString(path) {
			return time.Duration(r.TTL)
		}
	}
	return 0
}
