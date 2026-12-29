// Package authz implements angband-authz, an Envoy ext_authz (gRPC) service that swaps
// Sandcat-style placeholders (ANGBAND_PH_<NAME>) for real secrets in request headers.
//
// subst.go is pure logic (no I/O): headers + host + grant → allow (with header changes) or deny.
package authz

import (
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Secret is one credential the gateway can inject.
type Secret struct {
	Name         string            // e.g. GITHUB_TOKEN
	Placeholder  string            // e.g. ANGBAND_PH_GITHUB_TOKEN (may carry a prefix such as ghp_)
	Kind         string            // the source type: file, anthropic-wif, google-wif, github-app
	Value        string            // real value; never logged
	Hosts        []string          // allowed destination hosts (path.Match patterns, e.g. "*.github.com")
	Surfaces     []string          // allowed request headers (lowercase), e.g. ["authorization"]
	Unavailable  string            // non-empty: the value couldn't be obtained (why); requests using it are denied
	Source       CredentialSource  // nil: static Value (source "file"); else the value is fetched when used
	Scopable     bool              // github-app: an AgentGrant may narrow it to some repositories
	Ceiling      []string          // github-app: the repositories any agent may get (empty: the whole installation)
	Installation bool              // github-app: a grant may hold it unscoped (the catalog's installation: true)
	Owner        string            // github-app: the catalog's installation's account ("": only short names mean it)
	APIURL       string            // github-app: the API it calls ("": GitHub's)
	WIF          *WIFConfig        // anthropic-wif: its settings, when its token endpoint is one it may call
	LinkedOnly   bool              // anthropic-wif, google-wif: no IDs of its own, only a repository's linked organization's (step 17)
	Template     bool              // github-app: no installation of its own, only the organizations' (step 17)
	Ambiguous    string            // non-empty: the plain placeholder of a scope over several owners (why it's denied)
	Inject       *InjectSpec       // non-nil: no placeholder; set as this header for granted agents on its hosts
	Personal     bool              // scope user: the value is the agent's user's, from PerUser (Value is unused)
	PerUser      map[string]string // a personal secret's values, by user id; never logged
}

// forUser is a personal secret as one user's agents see it: their value, or unavailable. Others are returned as is.
func (s *Secret) forUser(user string) *Secret {
	if !s.Personal {
		return s
	}
	c := *s
	c.PerUser = nil
	switch v, ok := s.PerUser[user]; {
	case user == "":
		c.Unavailable = "a personal secret, and the agent's namespace has no user"
	case !ok:
		c.Unavailable = "no value of this personal secret for user " + user
	default:
		c.Value = v
	}
	return &c
}

// resolve returns the real value, from Value or from the Source. Errors mean the request is denied.
func (s *Secret) resolve() (string, error) {
	if s.Unavailable != "" {
		return "", fmt.Errorf("%s", s.Unavailable)
	}
	if s.Source == nil {
		return NormalizeValue(s.Value), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := s.Source.Value(ctx)
	return NormalizeValue(v), err
}

// Decision is the outcome for one request.
type Decision struct {
	Allow  bool
	Set    map[string]string // headers to overwrite (lowercase name → value)
	Used   []string          // names of secrets substituted, for the log
	Reason string            // why it was denied (or "" when allowed), for the caller and the log
	Code   string            // the same as a fixed code (Deny*), for metrics: no host, agent or value in it
	Leak   bool              // the deny is a placeholder leak (as opposed to e.g. an unknown caller)
	Secret string            // for a leak: the catalog secret whose placeholder leaked ("" if unknown)
	Answer string            // allowed, and answered here, with this JSON body: the request goes nowhere (google.go)
	Detail string            // internal detail for the log only (never sent to the caller)
}

// anyPlaceholder matches the core of every placeholder, known or not.
var anyPlaceholder = regexp.MustCompile(`ANGBAND_PH_[A-Z0-9_]+`)

// Deny codes: why a request was denied, as a fixed set (metric attributes must not carry hosts, agents or values).
const (
	DenyNoPolicy              = "no_policy"
	DenyUnknownCaller         = "unknown_caller"
	DenyNoGrant               = "no_grant"
	DenyGrantNotAccepted      = "grant_not_accepted"
	DenyGrantExpired          = "grant_expired"
	DenyHostNotAllowed        = "host_not_allowed"
	DenySecretNotGranted      = "secret_not_granted"
	DenySecretWrongHost       = "secret_wrong_host"
	DenySecretWrongHeader     = "secret_wrong_header"
	DenyUnknownPlaceholder    = "unknown_placeholder"
	DenyCredentialUnavailable = "credential_unavailable"
	// A github-app secret's plain placeholder when its scope spans several owners: which installation is unsaid.
	DenyAmbiguousInstallation = "ambiguous_installation"
	// Google's token endpoint (googleTokenHost), which angband-authz answers itself or refuses: never passed on.
	DenyNotAnswered = "not_answered"
	// A github-app secret's placeholder for an owner its grant's scope doesn't name.
	DenyOwnerNotInScope = "owner_not_in_scope"
)

func deny(code string, leak bool, format string, a ...any) Decision {
	return Decision{Allow: false, Code: code, Leak: leak, Reason: fmt.Sprintf(format, a...)}
}

func leakOf(code, secret, format string, a ...any) Decision {
	d := deny(code, true, format, a...)
	d.Secret = secret
	return d
}

// NormalizeValue strips whitespace and a UTF-8 BOM (common cause of 401s, as in Sandcat).
func NormalizeValue(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "\uFEFF")
}

func hostAllowed(host string, patterns []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, p := range patterns {
		if ok, _ := path.Match(strings.ToLower(p), host); ok {
			return true
		}
	}
	return false
}

// StripPort removes a ":port" suffix from an authority.
func StripPort(authority string) string {
	if i := strings.LastIndexByte(authority, ':'); i > 0 && !strings.Contains(authority[i:], "]") {
		return authority[:i]
	}
	return authority
}

// Decide applies the placeholder rules to one request.
//
//	headers: request headers, lowercase names (pseudo-headers such as :path included)
//	host:    destination host (no port)
//	known:   every configured secret (to recognise placeholders, even ones not granted)
//	granted: names of the secrets this caller may use
//
// Rules: a placeholder may appear only in an allowed surface (header) of a granted secret going to one
// of its hosts; in "authorization" it is substituted (Basic credentials are decoded first). Anything
// else carrying a placeholder → deny (leak). Requests without placeholders are allowed unchanged.
func Decide(headers map[string]string, host string, known []*Secret, granted map[string]bool) Decision {
	// Longest placeholders first, so "ghp_ANGBAND_PH_X" is matched before "ANGBAND_PH_X".
	secrets := append([]*Secret(nil), known...)
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i].Placeholder) > len(secrets[j].Placeholder) })

	set := map[string]string{}
	used := map[string]bool{}

	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names) // deterministic decisions and reasons

	// Injected secrets have no placeholder: never matched in headers (an empty string is in every one).
	withPH := secrets[:0:0]
	for _, s := range secrets {
		if s.Placeholder != "" {
			withPH = append(withPH, s)
		}
	}
	secrets = withPH
	// The placeholders by their core (ANGBAND_PH_…), to tell an owner's placeholder (…__<OWNER>) not given to this
	// caller from an unknown one.
	cores := map[string]*Secret{}
	for _, s := range secrets {
		cores[anyPlaceholder.FindString(s.Placeholder)] = s
	}

	for _, name := range names {
		value := headers[name]
		basic := false
		scan := value
		if name == "authorization" && len(value) > 6 && strings.EqualFold(value[:6], "basic ") {
			if raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value[6:])); err == nil {
				scan, basic = string(raw), true
			}
		}
		if !anyPlaceholder.MatchString(scan) {
			continue
		}
		for _, tok := range anyPlaceholder.FindAllString(scan, -1) {
			if cores[tok] != nil {
				continue
			}
			for core, s := range cores {
				if strings.HasPrefix(tok, core+"__") && !strings.Contains(core, "__") {
					if !granted[s.Name] {
						return leakOf(DenySecretNotGranted, s.Name, "secret %s not granted to this caller", s.Name)
					}
					return leakOf(DenyOwnerNotInScope, s.Name, "secret %s: %s names an owner outside its grant's scope", s.Name, tok)
				}
			}
		}

		replaced := scan
		for _, s := range secrets {
			if !strings.Contains(replaced, s.Placeholder) {
				continue
			}
			switch {
			case !granted[s.Name]:
				return leakOf(DenySecretNotGranted, s.Name, "secret %s not granted to this caller", s.Name)
			case !hostAllowed(host, s.Hosts):
				return leakOf(DenySecretWrongHost, s.Name, "secret %s not allowed for host %s", s.Name, host)
			case !contains(s.Surfaces, name):
				return leakOf(DenySecretWrongHeader, s.Name, "secret %s not allowed in header %s", s.Name, name)
			case s.Ambiguous != "":
				return deny(DenyAmbiguousInstallation, false, "secret %s: %s", s.Name, s.Ambiguous)
			}
			v, err := s.resolve()
			if err != nil {
				d := deny(DenyCredentialUnavailable, false, "credential unavailable for secret %s", s.Name)
				d.Detail = err.Error()
				return d
			}
			replaced = strings.ReplaceAll(replaced, s.Placeholder, v)
			used[s.Name] = true
		}
		if anyPlaceholder.MatchString(replaced) {
			return deny(DenyUnknownPlaceholder, true, "unknown placeholder %s in header %s", anyPlaceholder.FindString(replaced), name)
		}
		if basic {
			replaced = value[:6] + base64.StdEncoding.EncodeToString([]byte(replaced))
		}
		set[name] = replaced
	}

	// Injected secrets: for a granted secret whose hosts include this one, set its header, overwriting the agent's
	// (and any substitution above). Two for one header is ambiguous: denied, rather than picking one.
	injected := map[string]*Secret{}
	var inject []*Secret
	for _, s := range known {
		if s.Inject == nil || !granted[s.Name] || !hostAllowed(host, s.Hosts) {
			continue
		}
		if other, dup := injected[s.Inject.Header]; dup {
			return deny(DenyCredentialUnavailable, false, "secrets %s and %s both set header %s for host %s", other.Name, s.Name, s.Inject.Header, host)
		}
		injected[s.Inject.Header] = s
		inject = append(inject, s)
	}
	for _, s := range inject {
		v, err := s.resolve()
		if err != nil {
			d := deny(DenyCredentialUnavailable, false, "credential unavailable for secret %s", s.Name)
			d.Detail = err.Error()
			return d
		}
		switch s.Inject.Scheme {
		case "basic":
			v = "Basic " + base64.StdEncoding.EncodeToString([]byte(v))
		case "bearer":
			v = "Bearer " + v
		}
		set[s.Inject.Header] = v
		used[s.Name] = true
	}

	d := Decision{Allow: true, Set: set}
	for n := range used {
		d.Used = append(d.Used, n)
	}
	sort.Strings(d.Used)
	return d
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
