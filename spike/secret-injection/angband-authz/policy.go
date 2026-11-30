package main

import (
	"crypto/rsa"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// GrantsFile is the content of the angband-grants ConfigMap (key grants.yaml).
type GrantsFile struct {
	Secrets map[string]SecretSpec `json:"secrets"`
	Runs    map[string]RunGrant   `json:"runs"`
}

// SecretSpec describes a secret without its value. Values come from files named after the secret.
type SecretSpec struct {
	Placeholder string      `json:"placeholder"`
	Hosts       []string    `json:"hosts"`
	Surfaces    []string    `json:"surfaces"`
	Source      *SourceSpec `json:"source,omitempty"`
}

// SourceSpec says where a secret's value comes from. "file" (the default) reads the file named after
// the secret. "anthropic-wif" (6b): workload identity federation, no stored value. "github-app" (7):
// installation tokens minted with the App's private key.
type SourceSpec struct {
	Type            string `json:"type"`
	WIFConfig              // anthropic-wif settings (flattened: federationRuleId, organizationId, ...)
	GitHubAppConfig        // github-app settings (flattened: clientId, installationId, privateKey, ...)
}

// Sources builds (or reuses) the sources of minted secrets. A nil field makes that type unavailable.
type Sources struct {
	WIF       func(name string, cfg WIFConfig) CredentialSource
	GitHubApp func(name string, cfg GitHubAppConfig, key *rsa.PrivateKey) CredentialSource
	// ExtraTokenHosts adds hosts that token endpoints may use (from the Deployment, never from the grants).
	ExtraTokenHosts []string
}

// defaultTokenHosts are the only hosts angband-authz sends identity material (a ServiceAccount JWT, an App JWT) to.
// The grants can set tokenUrl/apiUrl; without this check, whoever edits them could collect those JWTs.
var defaultTokenHosts = []string{"api.anthropic.com", "api.github.com"}

// checkTokenEndpoint accepts "" (the source's default) or an https URL whose host is allowed.
func checkTokenEndpoint(raw string, extra []string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return fmt.Errorf("token endpoint %q must be an https URL", raw)
	}
	if u.Port() != "" && u.Port() != "443" {
		return fmt.Errorf("token endpoint %q: only port 443", raw)
	}
	h := strings.ToLower(u.Hostname())
	for _, ok := range append(append([]string{}, defaultTokenHosts...), extra...) {
		if h == strings.ToLower(ok) {
			return nil
		}
	}
	return fmt.Errorf("token endpoint host %s is not allowed (allowed: %s; more only through ANGBAND_EXTRA_TOKEN_HOSTS)", h,
		strings.Join(append(append([]string{}, defaultTokenHosts...), extra...), ", "))
}

// RunGrant is what one run may do: which secrets it may use, and which hosts it may reach at all.
type RunGrant struct {
	Secrets []string `json:"secrets"`
	Hosts   []string `json:"hosts"`
}

// Policy is an immutable snapshot: the secrets (with values) and the per-run grants.
type Policy struct {
	Secrets []*Secret
	Runs    map[string]RunGrant
}

// ParseGrants builds a Policy. readValue returns the real value of a secret by name.
// Errors are returned rather than partially applied: the caller keeps the previous policy.
func ParseGrants(data []byte, readValue func(name string) (string, error), src Sources) (*Policy, error) {
	var f GrantsFile
	if err := yaml.UnmarshalStrict(data, &f); err != nil {
		return nil, fmt.Errorf("parse grants: %w", err)
	}
	p := &Policy{Runs: f.Runs}
	if p.Runs == nil {
		p.Runs = map[string]RunGrant{}
	}
	names := make([]string, 0, len(f.Secrets))
	for n := range f.Secrets {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		spec := f.Secrets[n]
		if spec.Placeholder == "" || len(spec.Hosts) == 0 || len(spec.Surfaces) == 0 {
			return nil, fmt.Errorf("secret %s: placeholder, hosts and surfaces are required", n)
		}
		if !anyPlaceholder.MatchString(spec.Placeholder) {
			return nil, fmt.Errorf("secret %s: placeholder must contain ANGBAND_PH_", n)
		}
		// A secret whose value can't be obtained is unavailable (requests using it are denied), not an error
		// for the whole policy: one unloaded or unconfigured secret must not take every run down.
		sec := &Secret{Name: n, Placeholder: spec.Placeholder, Hosts: spec.Hosts, Surfaces: spec.Surfaces}
		typ := "file"
		if spec.Source != nil && spec.Source.Type != "" {
			typ = spec.Source.Type
		}
		hasWIF := spec.Source != nil && spec.Source.WIFConfig != (WIFConfig{})
		hasApp := spec.Source != nil && !spec.Source.GitHubAppConfig.isZero()
		if (hasWIF && typ != "anthropic-wif") || (hasApp && typ != "github-app") {
			return nil, fmt.Errorf("secret %s: settings of another source type on a %s source", n, typ)
		}
		switch typ {
		case "file":
			if v, err := readValue(n); err != nil {
				sec.Unavailable = err.Error()
			} else {
				sec.Value = NormalizeValue(v)
			}
		case "anthropic-wif":
			switch err := spec.Source.WIFConfig.validate(); {
			case err != nil:
				sec.Unavailable = "anthropic-wif: " + err.Error()
			case checkTokenEndpoint(spec.Source.WIFConfig.TokenURL, src.ExtraTokenHosts) != nil:
				sec.Unavailable = "anthropic-wif: " + checkTokenEndpoint(spec.Source.WIFConfig.TokenURL, src.ExtraTokenHosts).Error()
			case src.WIF == nil:
				sec.Unavailable = "anthropic-wif: not available in this process"
			default:
				sec.Source = src.WIF(n, spec.Source.WIFConfig)
			}
		case "github-app":
			cfg := spec.Source.GitHubAppConfig
			if err := cfg.validate(); err != nil {
				sec.Unavailable = "github-app: " + err.Error()
			} else if err := checkTokenEndpoint(cfg.APIURL, src.ExtraTokenHosts); err != nil {
				sec.Unavailable = "github-app: " + err.Error()
			} else if src.GitHubApp == nil {
				sec.Unavailable = "github-app: not available in this process"
			} else if pemData, err := readValue(cfg.PrivateKey); err != nil {
				sec.Unavailable = "github-app: private key " + cfg.PrivateKey + ": " + err.Error()
			} else if key, err := ParseGitHubAppKey(pemData); err != nil {
				sec.Unavailable = "github-app: private key " + cfg.PrivateKey + ": " + err.Error()
			} else {
				sec.Source = src.GitHubApp(n, cfg, key)
			}
		default:
			return nil, fmt.Errorf("secret %s: unsupported source type %q", n, typ)
		}
		p.Secrets = append(p.Secrets, sec)
	}
	for run, g := range p.Runs {
		for _, s := range g.Secrets {
			if _, ok := f.Secrets[s]; !ok {
				return nil, fmt.Errorf("run %s: unknown secret %s", run, s)
			}
		}
	}
	return p, nil
}

// Authorize decides one request (option B: deny unless a known, granted run calls a host on its list).
// run is "" when the caller is not a known pod with a run label.
func Authorize(p *Policy, run, host string, headers map[string]string) Decision {
	if p == nil {
		return deny(false, "no policy loaded")
	}
	if run == "" {
		return deny(false, "unknown caller")
	}
	g, ok := p.Runs[run]
	if !ok {
		return deny(false, "no grant for run %s", run)
	}
	if !hostAllowed(host, g.Hosts) {
		return deny(false, "host %s not allowed for run %s", host, run)
	}
	granted := map[string]bool{}
	for _, s := range g.Secrets {
		granted[s] = true
	}
	return Decide(headers, host, p.Secrets, granted)
}
