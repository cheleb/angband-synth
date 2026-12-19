package authz

import (
	"fmt"
	"slices"
	"sync"
	"time"
)

// AgentGrantSpec is the spec of an AgentGrant (CRD angband.io/v1alpha1): what one agent may do.
// The API server already checked its shape; CheckGrant checks its meaning against the secret catalog.
type AgentGrantSpec struct {
	Secrets   []string         `json:"secrets"`
	Hosts     []string         `json:"hosts"`
	ExpiresAt *time.Time       `json:"expiresAt,omitempty"`
	Scopes    map[string]Scope `json:"scopes,omitempty"`
}

// Scope narrows a github-app secret for one agent, within the secret's ceiling.
type Scope struct {
	Repositories []string `json:"repositories"`
}

// AgentGrant is one grant: the agent is its name, in its namespace.
type AgentGrant struct {
	Namespace  string
	Name       string
	Generation int64
	Spec       AgentGrantSpec
	// User is the user its namespace belongs to ("" for none), set from the namespace's label by whoever holds the
	// grant, never from the grant itself: its personal secrets take this user's values.
	User string
}

// Reasons for the Accepted condition.
const (
	ReasonValid           = "Valid"
	ReasonUnknownSecret   = "UnknownSecret"
	ReasonScopeNotAllowed = "ScopeNotAllowed"
	ReasonNoPersonalValue = "NoPersonalValue"
	ReasonScopeRequired   = "ScopeRequired"
)

// CheckGrant says whether a grant is acceptable for the current catalog: every secret exists, every github-app secret
// is scoped (unless the catalog marks it installation: true), and every scope narrows a github-app secret within its
// ceiling. A grant that isn't accepted denies everything for its agent.
func CheckGrant(p *Policy, g *AgentGrant) (ok bool, reason, message string) {
	if p == nil {
		return false, "NoCatalog", "no secret catalog loaded"
	}
	byName := map[string]*Secret{}
	for _, s := range p.Secrets {
		byName[s.Name] = s
	}
	for _, n := range g.Spec.Secrets {
		if byName[n] == nil {
			return false, ReasonUnknownSecret, fmt.Sprintf("secret %s is not in the catalog", n)
		}
		// A personal secret: refused, with what to do, rather than accepted and then denied at each call
		// (decision 8 of 7g: no fallback to anyone else's value).
		if s := byName[n]; s.Personal {
			if g.User == "" {
				return false, ReasonNoPersonalValue, fmt.Sprintf("%s is a personal secret, and namespace %s has no user: start the agent in your own namespace", n, g.Namespace)
			}
			if s.PerUser[g.User] == "" {
				return false, ReasonNoPersonalValue, fmt.Sprintf("no %s for user %s: store it with angband secrets set %s (an admin: scripts/store.sh put --env <env> --user %s %s -)", n, g.User, n, g.User, n)
			}
		}
	}
	// A github-app secret reaches the repositories its grant names, never the whole installation by default
	// (decision 33): only one the catalog marks installation: true may go unscoped.
	for _, n := range g.Spec.Secrets {
		if s := byName[n]; s.Kind == "github-app" && !s.Installation {
			if _, ok := g.Spec.Scopes[n]; !ok {
				return false, ReasonScopeRequired, fmt.Sprintf("%s reaches the repositories its grant names: scope it (scopes.%s.repositories); only a secret the catalog marks installation: true may go unscoped", n, n)
			}
		}
	}
	for n, sc := range g.Spec.Scopes {
		s := byName[n]
		if s == nil || !slices.Contains(g.Spec.Secrets, n) {
			return false, ReasonScopeNotAllowed, fmt.Sprintf("scope for %s, which is not granted", n)
		}
		if !s.Scopable {
			return false, ReasonScopeNotAllowed, fmt.Sprintf("secret %s can't be scoped (only github-app secrets can)", n)
		}
		if len(sc.Repositories) == 0 {
			return false, ReasonScopeNotAllowed, fmt.Sprintf("scope for %s has no repositories", n)
		}
		if len(s.Ceiling) > 0 {
			for _, r := range sc.Repositories {
				if !slices.Contains(s.Ceiling, r) {
					return false, ReasonScopeNotAllowed, fmt.Sprintf("repository %s is outside %s's ceiling %v", r, n, s.Ceiling)
				}
			}
		}
	}
	return true, ReasonValid, "all secrets known, scopes within their ceilings"
}

// Authorize decides one request: deny unless a known agent, with an accepted and unexpired grant, calls a host
// on its list; then swap the placeholders of its secrets (narrowed to its scopes).
// agent is "" when the caller isn't a known pod with an agent label; g is nil when that agent has no grant.
func Authorize(p *Policy, g *AgentGrant, now time.Time, agent, host string, headers map[string]string) Decision {
	if p == nil {
		return deny(DenyNoPolicy, false, "no policy loaded")
	}
	if agent == "" {
		return deny(DenyUnknownCaller, false, "unknown caller")
	}
	if g == nil {
		return deny(DenyNoGrant, false, "no grant for agent %s", agent)
	}
	if ok, reason, msg := CheckGrant(p, g); !ok {
		d := deny(DenyGrantNotAccepted, false, "grant for agent %s not accepted (%s)", agent, reason)
		d.Detail = msg
		return d
	}
	if g.Spec.ExpiresAt != nil && !now.Before(*g.Spec.ExpiresAt) {
		return deny(DenyGrantExpired, false, "grant for agent %s expired", agent)
	}
	if !hostAllowed(host, g.Spec.Hosts) {
		return deny(DenyHostNotAllowed, false, "host %s not allowed for agent %s", host, agent)
	}
	granted := map[string]bool{}
	for _, s := range g.Spec.Secrets {
		granted[s] = true
	}
	secrets := p.Secrets
	if len(g.Spec.Scopes) > 0 || p.personal {
		// Copy the scoped secrets with a source narrowed to this agent's repositories, and the personal ones with
		// its user's value.
		secrets = make([]*Secret, 0, len(p.Secrets))
		for _, s := range p.Secrets {
			sc, scoped := g.Spec.Scopes[s.Name]
			ss, canScope := s.Source.(ScopedSource)
			if scoped && canScope && s.Unavailable == "" {
				c := *s
				c.Source = ss.Scoped(sc.Repositories)
				s = &c
			}
			secrets = append(secrets, s.forUser(g.User))
		}
	}
	return Decide(headers, host, secrets, granted)
}

// GrantStore holds the AgentGrants by namespace/name (fed by the informer).
type GrantStore struct {
	mu sync.RWMutex
	m  map[string]*AgentGrant
	// UserOf names the user of a namespace (nil: none). Get and All return the grants with User set from it, so a
	// namespace's user is always the current one, never one stored with the grant.
	UserOf func(namespace string) string
}

func NewGrantStore() *GrantStore { return &GrantStore{m: map[string]*AgentGrant{}} }

// withUser is g with its namespace's user (a copy: the stored grant is shared).
func (s *GrantStore) withUser(g *AgentGrant) *AgentGrant {
	if g == nil || s.UserOf == nil {
		return g
	}
	c := *g
	c.User = s.UserOf(g.Namespace)
	return &c
}

func grantKey(ns, name string) string { return ns + "/" + name }

func (s *GrantStore) Upsert(g *AgentGrant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[grantKey(g.Namespace, g.Name)] = g
}

func (s *GrantStore) Delete(ns, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, grantKey(ns, name))
}

// Get returns the grant of an agent, or nil.
func (s *GrantStore) Get(ns, name string) *AgentGrant {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.withUser(s.m[grantKey(ns, name)])
}

// All returns a snapshot of every grant (for status updates after a catalog reload).
func (s *GrantStore) All() []*AgentGrant {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*AgentGrant, 0, len(s.m))
	for _, g := range s.m {
		out = append(out, s.withUser(g))
	}
	return out
}
