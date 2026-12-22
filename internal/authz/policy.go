package authz

import (
	"cmp"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// GrantsFile is the content of the angband-grants ConfigMap (key grants.yaml).
// Since phase 9 it is only the secret catalog: what each agent may use is in its AgentGrant.
type GrantsFile struct {
	Secrets map[string]SecretSpec `json:"secrets"`
}

// SecretSpec describes a secret without its value. Values come from files named after the secret.
type SecretSpec struct {
	Placeholder string      `json:"placeholder"`
	Hosts       []string    `json:"hosts"`
	Surfaces    []string    `json:"surfaces"`
	Source      *SourceSpec `json:"source,omitempty"`
	// Inject: no placeholder; angband-authz sets the header itself on every request of an agent granted the secret
	// to one of its hosts (a corporate repository manager's read account: plans/phase-7f-artifact-cache.md, 13).
	Inject *InjectSpec `json:"inject,omitempty"`
	// Scope "user": a personal secret (plans/phase-7g-users.md, decision 5), such as a Claude subscription. Its value
	// is each user's own (PersonalValues); an agent gets the value of its namespace's user, never another's.
	Scope string `json:"scope,omitempty"`
}

// ScopeUser marks a personal secret.
const ScopeUser = "user"

// InjectSpec is the header an injected secret sets, overwriting whatever the agent sent.
type InjectSpec struct {
	Header string `json:"header"` // e.g. Authorization
	Scheme string `json:"scheme"` // basic (the value is user:password), bearer, or none (the value as is)
}

// injectSchemes are the schemes an injected secret may use.
var injectSchemes = map[string]bool{"basic": true, "bearer": true, "none": true}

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
	GitHubApp func(name string, cfg GitHubAppConfig, signer AppSigner) CredentialSource
	Transit   func(key string) AppSigner // nil: no secret store configured in this process
	// ExtraTokenHosts adds hosts that token endpoints may use (from the Deployment, never from the grants).
	ExtraTokenHosts []string
	// UserValues returns a personal secret's values by user id (nil: none in this process).
	UserValues func(name string) map[string]string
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

// httpToken is a header name (RFC 9110 token, lowercase here).
var httpToken = regexp.MustCompile(`^[a-z0-9!#$%&'*+.^_|~-]+$`)

// Policy is an immutable snapshot of the secret catalog (with values or sources).
type Policy struct {
	Secrets  []*Secret
	personal bool // some secret is personal: each request takes its user's values
	// installs are the other organizations' accepted installations, by owner (lower-cased): GitHubInstallations,
	// not the catalog. Set with WithInstallations; the catalog's own is each github-app secret's (Secret.Owner).
	installs map[string]Installation
	// anthropic are the accepted AnthropicOrganizations' IDs, by name (plans/anthropic-organizations.md, decision 4):
	// an installation's link names one. Set with WithAnthropic.
	anthropic map[string]WIFConfig
	newWIF    func(name string, cfg WIFConfig) CredentialSource // Sources.WIF: a linked organization's tokens
}

// WithAnthropic is the same policy with these accepted Anthropic organizations (IDs only, by name): a new snapshot.
func (p *Policy) WithAnthropic(orgs map[string]WIFConfig) *Policy {
	if p == nil {
		return nil
	}
	c := *p
	c.anthropic = orgs
	return &c
}

// anthropicOf is the Anthropic organization a repository's owner spends with an anthropic-wif secret (decision 4):
// nil for the catalog's own settings, else a linked organization's IDs; why is non-empty when it has none.
//
// The catalog's settings are its installation's: an owner that is a github-app secret's own, or any owner when the
// catalog names none and Angband has no installation on it (one organization, as before step 16). Another owner's
// are its GitHubInstallation's link, to an accepted AnthropicOrganization.
func (p *Policy) anthropicOf(owner string) (cfg *WIFConfig, why string) {
	if p.catalogOwner(owner) {
		return nil, ""
	}
	in, ok := p.installs[ownerKey(owner)]
	switch {
	case !ok && !p.namesOwner():
		return nil, ""
	case !ok:
		return nil, fmt.Sprintf("Angband has no accepted installation on %s, so no Anthropic organization there", owner)
	case in.Anthropic == "":
		return nil, fmt.Sprintf("%s is linked to no Anthropic organization, so no federation there "+
			"(an operator links it: kubectl patch ghi <its installation> --type merge -p '{\"spec\":{\"anthropic\":\"<name>\"}}')", owner)
	}
	c, ok := p.anthropic[in.Anthropic]
	if !ok {
		return nil, fmt.Sprintf("%s is linked to the Anthropic organization %s, which isn't accepted (kubectl get anthorg %s)", owner, in.Anthropic, in.Anthropic)
	}
	return &c, ""
}

// namesOwner is whether a github-app secret of the catalog names its installation's account.
func (p *Policy) namesOwner() bool {
	return slices.ContainsFunc(p.Secrets, func(s *Secret) bool { return s.Kind == "github-app" && s.Owner != "" })
}

// federatedFor is an anthropic-wif secret as a grant for repository owner uses it: the catalog's, or with the
// owner's Anthropic organization's IDs at the secret's own token endpoint, or unavailable (why).
func (p *Policy) federatedFor(s *Secret, owner string) *Secret {
	if s.Kind != "anthropic-wif" || s.Unavailable != "" || owner == "" {
		return s
	}
	cfg, why := p.anthropicOf(owner)
	if cfg == nil && why == "" {
		return s
	}
	c := *s
	switch {
	case why != "":
		c.Source, c.Unavailable = nil, "anthropic-wif: "+why
	case s.WIF == nil || p.newWIF == nil:
		c.Source, c.Unavailable = nil, "anthropic-wif: not available in this process"
	default:
		w := *cfg
		w.TokenURL, w.Audience = s.WIF.TokenURL, s.WIF.Audience
		c.WIF, c.Source = &w, p.newWIF(s.Name, w)
	}
	return &c
}

// WithInstallations is the same catalog with these accepted installations (by owner, lower-cased): a new snapshot,
// the receiver unchanged. One whose owner is a github-app secret's own is left out: the catalog's comes first.
func (p *Policy) WithInstallations(in map[string]Installation) *Policy {
	if p == nil {
		return nil
	}
	c := *p
	c.installs = map[string]Installation{}
	for k, v := range in {
		if !p.catalogOwner(k) {
			c.installs[ownerKey(k)] = v
		}
	}
	return &c
}

// catalogOwner is whether an owner is a github-app secret's own installation.
func (p *Policy) catalogOwner(owner string) bool {
	if p == nil {
		return false
	}
	for _, s := range p.Secrets {
		if s.Kind == "github-app" && s.Owner != "" && ownerKey(s.Owner) == ownerKey(owner) {
			return true
		}
	}
	return false
}

// GitHubAPI is the API the catalog's github-app secrets call (the first one's, by name): where angband-authz checks a
// GitHubInstallation. "" when there is none.
func (p *Policy) GitHubAPI() string {
	if p == nil {
		return ""
	}
	for _, s := range p.Secrets {
		if s.Kind == "github-app" {
			return cmp.Or(s.APIURL, defaultGitHubAPI)
		}
	}
	return ""
}

// WIFEndpoint is where an AnthropicOrganization's tokens are exchanged (plans/anthropic-organizations.md): the token
// endpoint and audience of the catalog's first anthropic-wif secret, by name. False with none.
func (p *Policy) WIFEndpoint() (WIFConfig, bool) {
	if p == nil {
		return WIFConfig{}, false
	}
	var names []string
	byName := map[string]*Secret{}
	for _, s := range p.Secrets {
		if s.Kind == "anthropic-wif" && s.WIF != nil {
			names = append(names, s.Name)
			byName[s.Name] = s
		}
	}
	if len(names) == 0 {
		return WIFConfig{}, false
	}
	sort.Strings(names)
	w := byName[names[0]].WIF
	return WIFConfig{TokenURL: w.TokenURL, Audience: w.Audience}, true
}

// ParseGrants builds a Policy. readValue returns the real value of a secret by name.
// Errors are returned rather than partially applied: the caller keeps the previous policy.
func ParseGrants(data []byte, readValue func(name string) (string, error), src Sources) (*Policy, error) {
	var f GrantsFile
	if err := yaml.UnmarshalStrict(data, &f); err != nil {
		return nil, fmt.Errorf("parse grants: %w", err)
	}
	p := &Policy{newWIF: src.WIF}
	names := make([]string, 0, len(f.Secrets))
	for n := range f.Secrets {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		spec := f.Secrets[n]
		var inject *InjectSpec
		if spec.Inject != nil {
			// No placeholder: the agent never sees anything of it, not even a stand-in.
			if spec.Placeholder != "" || len(spec.Surfaces) != 0 || len(spec.Hosts) == 0 {
				return nil, fmt.Errorf("secret %s: an injected secret has hosts, and no placeholder or surfaces", n)
			}
			h := strings.ToLower(spec.Inject.Header)
			if !httpToken.MatchString(h) || strings.HasPrefix(h, ":") || h == "host" {
				return nil, fmt.Errorf("secret %s: inject.header %q is not a header it may set", n, spec.Inject.Header)
			}
			if !injectSchemes[spec.Inject.Scheme] {
				return nil, fmt.Errorf("secret %s: inject.scheme %q (basic, bearer or none)", n, spec.Inject.Scheme)
			}
			if spec.Source != nil && spec.Source.Type != "" && spec.Source.Type != "file" {
				return nil, fmt.Errorf("secret %s: an injected secret's value comes from a file (source %s)", n, spec.Source.Type)
			}
			inject = &InjectSpec{Header: h, Scheme: spec.Inject.Scheme}
		} else {
			if spec.Placeholder == "" || len(spec.Hosts) == 0 || len(spec.Surfaces) == 0 {
				return nil, fmt.Errorf("secret %s: placeholder, hosts and surfaces are required", n)
			}
			if !anyPlaceholder.MatchString(spec.Placeholder) {
				return nil, fmt.Errorf("secret %s: placeholder must contain ANGBAND_PH_", n)
			}
		}
		// A secret whose value can't be obtained is unavailable (requests using it are denied), not an error
		// for the whole policy: one unloaded or unconfigured secret must not take every run down.
		sec := &Secret{Name: n, Placeholder: spec.Placeholder, Hosts: spec.Hosts, Surfaces: spec.Surfaces, Inject: inject}
		typ := "file"
		if spec.Source != nil && spec.Source.Type != "" {
			typ = spec.Source.Type
		}
		sec.Kind = typ
		switch spec.Scope {
		case "":
		case ScopeUser:
			// Only a stored value can be someone's own: a minted token is the organization's.
			if typ != "file" {
				return nil, fmt.Errorf("secret %s: a personal secret (scope user) has a file source, not %s", n, typ)
			}
			sec.Personal, sec.PerUser, p.personal = true, map[string]string{}, true
			if src.UserValues != nil {
				for id, v := range src.UserValues(n) {
					if v = NormalizeValue(v); v != "" && UserID.MatchString(id) {
						sec.PerUser[id] = v
					}
				}
			}
			p.Secrets = append(p.Secrets, sec)
			continue
		default:
			return nil, fmt.Errorf("secret %s: scope %q (user, or none)", n, spec.Scope)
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
			if checkTokenEndpoint(spec.Source.WIFConfig.TokenURL, src.ExtraTokenHosts) == nil {
				cfg := spec.Source.WIFConfig
				sec.WIF = &cfg
			}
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
			// Scopable even when unavailable: a grant's meaning doesn't depend on the key being there (its requests
			// are denied meanwhile).
			sec.Scopable, sec.Ceiling, sec.Installation, sec.Owner, sec.APIURL = true, cfg.Repositories, cfg.Installation, cfg.Owner, cfg.APIURL
			if err := cfg.validate(); err != nil {
				sec.Unavailable = "github-app: " + err.Error()
			} else if err := checkTokenEndpoint(cfg.APIURL, src.ExtraTokenHosts); err != nil {
				sec.Unavailable = "github-app: " + err.Error()
			} else if src.GitHubApp == nil {
				sec.Unavailable = "github-app: not available in this process"
			} else if cfg.Signer != nil {
				if src.Transit == nil {
					sec.Unavailable = "github-app: signer.transit, but no secret store configured (ANGBAND_STORE_ADDR)"
				} else {
					sec.Source = src.GitHubApp(n, cfg, src.Transit(cfg.Signer.Transit.Key))
				}
			} else if pemData, err := readValue(cfg.PrivateKey); err != nil {
				sec.Unavailable = "github-app: private key " + cfg.PrivateKey + ": " + err.Error()
			} else if key, err := ParseGitHubAppKey(pemData); err != nil {
				sec.Unavailable = "github-app: private key " + cfg.PrivateKey + ": " + err.Error()
			} else {
				sec.Source = src.GitHubApp(n, cfg, &LocalSigner{Key: key})
			}
			// Other organizations' installations sign with their own Transit keys (decision 9).
			if f, ok := sec.Source.(*GitHubAppFamily); ok {
				f.Transit = src.Transit
			}
		default:
			return nil, fmt.Errorf("secret %s: unsupported source type %q", n, typ)
		}
		p.Secrets = append(p.Secrets, sec)
	}
	return p, nil
}
