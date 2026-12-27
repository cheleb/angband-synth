package api

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// GitHub is the source of trust for repositories (plans/phase-8-api-and-web.md, decision 33, step 13a): someone's
// agent reaches a repository only if they have access to it on GitHub, asked at each start and each extension.

// GitHub's permission levels, as its permission field says them (maintain reads write, triage reads read).
var permissionRank = map[string]int{"none": 0, "read": 1, "write": 2, "admin": 3}

// reaches says whether a permission is at least the one needed.
func reaches(have, need string) bool {
	return permissionRank[have] >= permissionRank[need]
}

// mayWorkIn refuses a repository of an organization no admin granted the caller (plans/granted-organizations.md, step
// C): whatever their access on GitHub, which isn't asked. Admins need the grant too.
func mayWorkIn(u userdir.User, owner string) error {
	if slices.Contains(u.Organizations, strings.ToLower(owner)) {
		return nil
	}
	return forbidden("an admin hasn't granted you %s: ask one (angband users organizations %s %s grant)", owner, u.GitHub, owner)
}

// onGitHub checks with GitHub that the App reaches the repository and that the caller has at least the permission
// asked for, and returns owner/repo as GitHub spells it. Always the name GitHub gives: the caller's access to another
// owner's repository of the same name must never count for this one. GitHub is asked through the repository's
// owner's installation (step 14c): an accepted GitHubInstallation's, or the catalog's; an owner with none is refused
// before GitHub is asked (decision 8), and so is one no admin granted the caller (mayWorkIn).
func (s *Server) onGitHub(ctx context.Context, repository, need string) (string, error) {
	u := sessionOf(ctx).user
	failed := func(err error) error { return s.notAsked(ctx, repository, err) }
	owner, _, err := agent.ParseRepo(repository)
	if err != nil {
		return "", err
	}
	via, err := s.reachable(ctx, owner)
	if err != nil {
		return "", err
	}
	full, ok, err := s.Repositories.GitHub.Installed(ctx, via, repository)
	if err != nil {
		return "", failed(err)
	}
	// The same answer whether it exists or not: the caller may not know of it.
	if !ok {
		return "", conflict("Angband's GitHub App has no access to %s: an organization owner adds the repository to the App's installation", repository)
	}
	owner, repo, err := agent.ParseRepo(full)
	if err != nil {
		return "", err
	}
	p, err := s.Repositories.GitHub.PermissionOf(ctx, via, owner, repo, u.GitHubID)
	if err != nil {
		return "", failed(err)
	}
	if !reaches(p, need) {
		if need == "admin" {
			return "", forbidden("you aren't an admin of %s on GitHub", full)
		}
		return "", forbidden("you have %s access to %s on GitHub; this agent needs %s", levelOf(p), full, need)
	}
	return full, nil
}

// reachable says through which installation GitHub is asked about an owner's repositories (RepositoryGitHub's via), or
// refuses it before GitHub is asked: no accepted installation, or no admin's grant to the caller.
func (s *Server) reachable(ctx context.Context, owner string) (via string, err error) {
	in, err := s.installations(ctx)
	if err != nil {
		return "", err
	}
	if err := in.NotInstalled(owner); err != nil {
		return "", err
	}
	return in.Via(owner), mayWorkIn(sessionOf(ctx).user, owner)
}

// notAsked is GitHub not answering about something: why is in the log only.
func (s *Server) notAsked(ctx context.Context, what string, err error) error {
	s.Log.Error("GitHub: not asked", "about", what, "user", sessionOf(ctx).user.ID, "err", err)
	return unavailable("GitHub couldn't be asked about %s: try again, or ask an admin", what)
}

// levelOf is a permission as a sentence says it.
func levelOf(p string) string {
	if _, ok := permissionRank[p]; !ok || p == "none" {
		return "no"
	}
	return p
}

// mayReach is what an agent's start or extension asks GitHub: whether the caller may have an agent on the
// repository whose repository-scoped secrets are these.
func (s *Server) mayReach(ctx context.Context, repository string, scoped []string) (string, error) {
	return s.onGitHub(ctx, repository, s.needed(ctx, scoped))
}

// needed is the permission on GitHub an agent's repository-scoped secrets call for: write if any of them may write
// (the catalog's permissions), read otherwise. A catalog that can't be read calls for write: never less than due.
func (s *Server) needed(ctx context.Context, scoped []string) string {
	if len(scoped) == 0 {
		return "read"
	}
	perms, ok := s.catalogPermissions(ctx)
	if !ok {
		return "write"
	}
	for _, sec := range scoped {
		p, known := perms[sec]
		if !known {
			return "write"
		}
		for _, lvl := range p {
			if lvl == "write" || lvl == "admin" {
				return "write"
			}
		}
	}
	return "read"
}

// catalogPermissions are the catalog's github-app secrets' permissions, by secret; false when there's no catalog to
// read, or it can't be.
func (s *Server) catalogPermissions(ctx context.Context) (map[string]map[string]string, bool) {
	if s.Catalog == nil {
		return nil, false
	}
	cm, err := s.Own.CoreV1().ConfigMaps(s.Catalog.Namespace).Get(ctx, s.Catalog.Name, metav1.GetOptions{})
	if err != nil {
		s.Log.Warn("the catalog: not read", "configmap", s.Catalog.Namespace+"/"+s.Catalog.Name, "err", err)
		return nil, false
	}
	var c struct {
		Secrets map[string]struct {
			Source struct {
				Type        string            `json:"type"`
				Permissions map[string]string `json:"permissions"`
			} `json:"source"`
		} `json:"secrets"`
	}
	if err := yaml.Unmarshal([]byte(cm.Data["grants.yaml"]), &c); err != nil {
		s.Log.Warn("the catalog: not read", "err", err)
		return nil, false
	}
	out := map[string]map[string]string{}
	for n, sec := range c.Secrets {
		if sec.Source.Type == "github-app" {
			out[n] = sec.Source.Permissions
		}
	}
	return out, true
}

// upAccess checks the caller's access for a start: the profile's repository-scoped secrets say what's needed. It
// returns the repository as GitHub spells it. A profile no agent starts with is refused first, as the start would
// (agent.Config.Profile): RepositoryAccess answers with this too, and the two must agree. Without GitHub to ask
// (repositories off here), the admin's grant and the catalog's ceilings are the only limits.
func (s *Server) upAccess(ctx context.Context, owner, repo, profile string) (string, string, error) {
	if s.Repositories == nil {
		return owner, repo, mayWorkIn(sessionOf(ctx).user, owner)
	}
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return "", "", err
	}
	if profile == "" {
		profile = agent.DefaultProfile
	}
	p, err := cfg.Profile(profile)
	if err != nil {
		return "", "", err
	}
	full, err := s.mayReach(ctx, owner+"/"+repo, p.RepoScoped)
	if err != nil {
		return "", "", err
	}
	o, r, err := agent.ParseRepo(full)
	return o, r, err
}

// extendAccess checks the caller's access for an extension: the agent's grant's scoped secrets say what's needed.
func (s *Server) extendAccess(ctx context.Context, st agent.Status) error {
	if st.Repo == "" {
		return fmt.Errorf("agent %s: no repository", st.Name)
	}
	if s.Repositories == nil {
		owner, _, _ := strings.Cut(st.Repo, "/")
		return mayWorkIn(sessionOf(ctx).user, owner)
	}
	ac := sessionOf(ctx).agents
	g, err := ac.Dyn.Resource(agent.GrantGVR).Namespace(ac.Namespace).Get(ctx, st.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	m, _, _ := unstructured.NestedMap(g.Object, "spec", "scopes")
	_, err = s.mayReach(ctx, st.Repo, slices.Sorted(maps.Keys(m)))
	return err
}

// extendFederated refuses to extend an agent holding the organization's access (a choice marked byGrant) for a user
// whose grant on its repository's organization was taken back (step 15b), or where that organization has no Anthropic
// organization any more (decision 8). The session's installations are read first.
func (s *Server) extendFederated(ctx context.Context, st agent.Status) error {
	ss := sessionOf(ctx)
	cfg, err := agent.LoadConfig(ctx, ss.agents.KC, ss.agents.Dyn, ss.agents.Namespace)
	if err != nil {
		return err
	}
	owner, _, _ := strings.Cut(st.Repo, "/")
	for _, prov := range slices.Sorted(maps.Keys(cfg.Credentials)) {
		pr := cfg.Credentials[prov]
		for _, choice := range slices.Sorted(maps.Keys(pr.Choices)) {
			if c := pr.Choices[choice]; c.ByGrant && slices.Contains(st.Secrets, c.Secret) {
				if err := mayUseFederated(ss.user, owner, prov, choice); err != nil {
					return err
				}
				if err := noAnthropic(ss.agents.Installations, owner, prov, choice); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// mayUseFederated refuses the organization's access (a choice marked byGrant) to a user an admin hasn't granted it,
// for their agents, on the repository's organization: with what to do instead.
func mayUseFederated(u userdir.User, owner, prov, choice string) error {
	if u.Federated[strings.ToLower(owner)].Agents {
		return nil
	}
	return forbidden("%s=%s is the organization's access, and an admin hasn't granted it to you on %s for your agents: "+
		"use your own subscription (--anthropic personal, after angband secrets set CLAUDE_OAUTH), or ask an admin "+
		"(angband users federated %s %s agents)", prov, choice, owner, u.GitHub, owner)
}

// noAnthropic refuses the organization's access on a repository whose organization has no Anthropic organization
// (plans/anthropic-organizations.md, decision 8): angband-authz would refuse its grant (NoAnthropicOrganization).
func noAnthropic(in *agent.Installations, owner, prov, choice string) error {
	why := in.NoAnthropic(owner)
	if why == "" {
		return nil
	}
	return &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: fmt.Sprintf("%s=%s is the organization's access, and %s: "+
		"use your own subscription (--anthropic personal), or ask an admin to link it (angband organizations anthropic %s <name>)",
		prov, choice, why, owner)}
}

func unavailable(format string, a ...any) *Problem {
	return &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: fmt.Sprintf(format, a...)}
}
