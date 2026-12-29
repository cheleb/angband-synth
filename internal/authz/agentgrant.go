package authz

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cheleb/angband-synth/api/v1alpha1"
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
	// Federated is that user's grants of the organization's access, by organization (lower-cased), from their User
	// object, set like User.
	Federated map[string]v1alpha1.FederatedAccess
	// Repo is the repository the grant is for (owner/repo, its annotation angband.io/repo), and CreatedBy who wrote
	// it (its label angband.io/created-by: angband-api for an agent, angband-controller for a run). Only angband-api,
	// the controller and an admin write grants in a user's namespace (their admission policies).
	Repo, CreatedBy string
}

// Who wrote a grant (the label), and what it names (the annotation).
const (
	LabelCreatedBy  = "angband.io/created-by"
	AnnotationRepo  = "angband.io/repo"
	ControllerGrant = "angband-controller" // a run's: the organization's access needs the grant for runs
)

// Reasons for the Accepted condition.
const (
	ReasonValid           = "Valid"
	ReasonUnknownSecret   = "UnknownSecret"
	ReasonScopeNotAllowed = "ScopeNotAllowed"
	ReasonNoPersonalValue = "NoPersonalValue"
	ReasonScopeRequired   = "ScopeRequired"
	// ReasonFederatedNotGranted: the organization's access (an anthropic-wif secret) in a user's namespace, and an
	// admin hasn't granted that user it on the grant's repository's organization (plans/several-organizations.md,
	// step 15b).
	ReasonFederatedNotGranted = "FederatedNotGranted"
	// ReasonUnknownInstallation: a scope names owner/repo of an organization with no accepted installation (neither
	// the catalog's owner nor an accepted GitHubInstallation's).
	ReasonUnknownInstallation = "UnknownInstallation"
	// ReasonNoAnthropicOrganization: an anthropic-wif secret, for a repository whose organization has no Anthropic
	// organization (plans/anthropic-organizations.md, decision 4): unlinked, or linked to one that isn't accepted.
	ReasonNoAnthropicOrganization = "NoAnthropicOrganization"
	// ReasonNoGoogleCloudProject: a google-wif secret, for a repository whose organization has no Google Cloud project
	// (plans/antigravity-harness.md, decision 11): unlinked, or linked to one that isn't accepted. An admin's grant of the
	// organization's access isn't enough.
	ReasonNoGoogleCloudProject = "NoGoogleCloudProject"
	// ReasonNoRepository: an anthropic-wif secret with no IDs of its own (or a google-wif one), in a grant naming no repository (the shared
	// namespace's): no organization to take an Anthropic organization from (plans/catalog-free-organizations.md,
	// decision 4).
	ReasonNoRepository = "NoRepository"
	// ReasonOwnerRequired: a github-app secret with no installation of its own, and a scope naming a repository
	// without its owner (decision 5).
	ReasonOwnerRequired = "OwnerRequired"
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
	if ok, msg := federatedGranted(byName, g); !ok {
		return false, ReasonFederatedNotGranted, msg
	}
	if reason, msg := p.noAnthropic(byName, g); msg != "" {
		return false, reason, msg
	}
	if reason, msg := p.noGoogle(byName, g); msg != "" {
		return false, reason, msg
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
		for _, r := range sc.Repositories {
			if owner, _ := splitRepo(r); owner == "" && s.Template {
				return false, ReasonOwnerRequired, fmt.Sprintf("repository %s: %s has no installation of its own, so name its owner (owner/repo)", r, n)
			}
			if owner, _ := splitRepo(r); owner != "" && !s.ownOwner(owner) {
				if _, ok := p.installs[ownerKey(owner)]; !ok {
					return false, ReasonUnknownInstallation, fmt.Sprintf("repository %s: Angband has no accepted installation on %s "+
						"(the catalog's %s is %s; another organization needs its GitHubInstallation)", r, owner, n, cmp.Or(s.Owner, "unnamed"))
				}
			}
			if len(s.Ceiling) > 0 && !slices.ContainsFunc(s.Ceiling, func(c string) bool { return s.sameRepo(c, r) }) {
				return false, ReasonScopeNotAllowed, fmt.Sprintf("repository %s is outside %s's ceiling %v", r, n, s.Ceiling)
			}
		}
	}
	return true, ReasonValid, "all secrets known, scopes within their ceilings"
}

// federatedGranted checks the organization's access (any anthropic-wif or google-wif secret: one grant covers both) in a user's namespace: their grant on
// the repository's organization, for agents, or for runs if the controller wrote it. The repository is the grant's
// annotation, which its scopes must agree with. The shared namespace (no user) is the operator's: not checked here.
func federatedGranted(byName map[string]*Secret, g *AgentGrant) (bool, string) {
	if g.User == "" {
		return true, ""
	}
	wif := ""
	for _, n := range g.Spec.Secrets {
		if k := byName[n].Kind; k == "anthropic-wif" || k == googleWIF {
			wif = n
			break
		}
	}
	if wif == "" {
		return true, ""
	}
	owner, repo, ok := strings.Cut(g.Repo, "/")
	if !ok || owner == "" || repo == "" {
		return false, fmt.Sprintf("%s is the organization's access, and the grant names no repository (annotation %s): start the agent again", wif, AnnotationRepo)
	}
	for n, sc := range g.Spec.Scopes {
		for _, r := range sc.Repositories {
			if !strings.EqualFold(r, repo) && !strings.EqualFold(r, g.Repo) {
				return false, fmt.Sprintf("the grant is for %s, and its scope for %s names %s", g.Repo, n, r)
			}
		}
	}
	a, what := g.Federated[strings.ToLower(owner)], "agents"
	granted := a.Agents
	if g.CreatedBy == ControllerGrant {
		granted, what = a.Runs, "runs"
	}
	if granted {
		return true, ""
	}
	return false, fmt.Sprintf("%s is the organization's access, and no admin granted user %s it on %s for %s (angband users federated <who> %s %s)",
		wif, g.User, owner, what, owner, what)
}

// noAnthropic says why a grant's anthropic-wif secret has no Anthropic organization for its repository's owner, or
// "". A grant naming no repository (the shared namespace's) spends the catalog's, if it has IDs of its own.
func (p *Policy) noAnthropic(byName map[string]*Secret, g *AgentGrant) (reason, msg string) {
	owner, _, _ := strings.Cut(g.Repo, "/")
	for _, n := range g.Spec.Secrets {
		s := byName[n]
		if s.Kind != "anthropic-wif" {
			continue
		}
		if owner == "" {
			if s.LinkedOnly {
				return ReasonNoRepository, fmt.Sprintf("%s: %s; start agents with the organization's access in your own namespace, on a repository", n, noRepository)
			}
			continue
		}
		if _, why := p.anthropicOf(owner, !s.LinkedOnly); why != "" {
			return ReasonNoAnthropicOrganization, fmt.Sprintf("%s for %s: %s", n, g.Repo, why)
		}
	}
	return "", ""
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
	// The scoped secrets get a source narrowed to this agent's repositories, through each one's installation, with a
	// placeholder per owner; the personal ones get its user's value; the federated ones its repository's organization's
	// Anthropic organization or Google Cloud project.
	owner, _, _ := strings.Cut(g.Repo, "/")
	secrets := make([]*Secret, 0, len(p.Secrets))
	for _, s := range p.Secrets {
		sc, scoped := g.Spec.Scopes[s.Name]
		if _, canScope := s.Source.(ScopedSource); canScope && s.Unavailable == "" && granted[s.Name] {
			secrets = append(secrets, p.byInstallation(s, sc.Repositories, scoped)...)
			continue
		}
		if granted[s.Name] {
			s = p.federatedFor(s, owner)
		}
		secrets = append(secrets, s.forUser(g.User))
	}
	d := Decide(headers, host, secrets, granted)
	if d.Allow && isGoogleTokenHost(host) {
		return answerGoogleToken(headers, secrets, granted)
	}
	return d
}

// ownOwner is whether owner is the catalog's own installation of this github-app secret.
func (s *Secret) ownOwner(owner string) bool {
	return s.Owner != "" && ownerKey(owner) == ownerKey(s.Owner)
}

// installOf is the installation a scope's repository goes through: "" for the catalog's own (a short name, or its
// owner), else the owner, lower-cased, and the repository's short name.
func (s *Secret) installOf(r string) (install, name string) {
	owner, name := splitRepo(r)
	if owner == "" || s.ownOwner(owner) {
		return "", name
	}
	return ownerKey(owner), name
}

// sameRepo is whether two of this secret's repository names are the same repository (a short name and its owner's).
func (s *Secret) sameRepo(a, b string) bool {
	ia, na := s.installOf(a)
	ib, nb := s.installOf(b)
	return ia == ib && na == nb
}

// OwnerPlaceholder is the placeholder of a github-app secret for one owner (decision 7): ANGBAND_PH_<NAME>__<OWNER>,
// the owner upper-cased with - as _ (logins have no _, and are case-insensitive: one-to-one). A prefix (ghp_) stays.
func OwnerPlaceholder(placeholder, owner string) string {
	loc := anyPlaceholder.FindStringIndex(placeholder)
	if loc == nil {
		return placeholder
	}
	return placeholder[:loc[1]] + "__" + strings.ToUpper(strings.ReplaceAll(owner, "-", "_")) + placeholder[loc[1]:]
}

// byInstallation is a granted github-app secret as this grant uses it (decisions 6 and 7): its plain placeholder for
// the scope's only owner (the catalog's installation when unscoped), denied with several; and a placeholder per owner
// it may use, each through that owner's installation, narrowed to that owner's repositories of the scope. Unscoped
// (installation: true), every accepted installation, whole.
func (p *Policy) byInstallation(s *Secret, repos []string, scoped bool) []*Secret {
	type via struct {
		owner string // as the placeholder spells it ("": the catalog's installation has no owner, so no placeholder)
		src   CredentialSource
		why   string // non-empty: unavailable
	}
	through := func(install string) (ScopedSource, string, string) {
		if install == "" {
			return s.Source.(ScopedSource), s.Owner, ""
		}
		in := p.installs[install]
		if is, ok := s.Source.(InstallationSource); ok {
			if src := is.ForInstallation(in); src != nil {
				return src, in.Owner, ""
			}
		}
		return nil, in.Owner, "github-app: no secret store in this process to sign for " + in.Owner + "'s App"
	}
	var vias []via
	if scoped {
		byInstall := map[string][]string{}
		for _, r := range repos {
			i, name := s.installOf(r)
			byInstall[i] = append(byInstall[i], name)
		}
		for _, i := range slices.Sorted(maps.Keys(byInstall)) {
			src, owner, why := through(i)
			v := via{owner: owner, why: why}
			if src != nil {
				v.src = src.Scoped(byInstall[i])
			}
			vias = append(vias, v)
		}
	} else {
		if !s.Template {
			vias = append(vias, via{owner: s.Owner, src: s.Source})
		}
		for _, i := range slices.Sorted(maps.Keys(p.installs)) {
			src, owner, why := through(i)
			v := via{owner: owner, why: why}
			if src != nil {
				v.src = src
			}
			vias = append(vias, v)
		}
	}
	with := func(v via, placeholder string) *Secret {
		c := *s
		c.Placeholder, c.Source = placeholder, v.src
		if v.why != "" {
			c.Unavailable = v.why
		}
		return &c
	}
	var out []*Secret
	if s.Template && !scoped {
		// No installation of its own: the plain placeholder means none of them; each owner's does (decision 1).
		c := *s
		c.Source, c.Ambiguous = nil, fmt.Sprintf("%s has no installation of its own: name the owner (%s)", s.Name, OwnerPlaceholder(s.Placeholder, "<OWNER>"))
		out = append(out, &c)
	} else if !scoped || len(vias) == 1 {
		out = append(out, with(vias[0], s.Placeholder))
	} else {
		c := *s
		owners := make([]string, 0, len(vias))
		for _, v := range vias {
			owners = append(owners, cmp.Or(v.owner, "the catalog's"))
		}
		c.Source, c.Ambiguous = nil, fmt.Sprintf("its scope spans %s: name the owner (%s)",
			strings.Join(owners, ", "), OwnerPlaceholder(s.Placeholder, "<OWNER>"))
		out = append(out, &c)
	}
	for _, v := range vias {
		if v.owner != "" {
			out = append(out, with(v, OwnerPlaceholder(s.Placeholder, v.owner)))
		}
	}
	return out
}

// GrantStore holds the AgentGrants by namespace/name (fed by the informer).
type GrantStore struct {
	mu sync.RWMutex
	m  map[string]*AgentGrant
	// UserOf names the user of a namespace (nil: none). Get and All return the grants with User set from it, so a
	// namespace's user is always the current one, never one stored with the grant.
	UserOf func(namespace string) string
	// FederatedOf is a user's grants of the organization's access (nil: none), set with User.
	FederatedOf func(user string) map[string]v1alpha1.FederatedAccess
}

func NewGrantStore() *GrantStore { return &GrantStore{m: map[string]*AgentGrant{}} }

// withUser is g with its namespace's user (a copy: the stored grant is shared).
func (s *GrantStore) withUser(g *AgentGrant) *AgentGrant {
	if g == nil || s.UserOf == nil {
		return g
	}
	c := *g
	c.User = s.UserOf(g.Namespace)
	if s.FederatedOf != nil && c.User != "" {
		c.Federated = s.FederatedOf(c.User)
	}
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
