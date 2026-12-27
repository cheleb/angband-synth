package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/controller"
	"github.com/cheleb/angband-synth/internal/trigger"
)

// Declaring repositories (plans/phase-8-api-and-web.md, decisions 23 and 24, step 7b). No user has rights on the
// cluster's Repository objects, so the API writes them with its own, after its own checks: who declares one is its
// admin on GitHub; who changes one declared it. An Angband admin changes anyone's, as themselves. An admission policy
// holds both: the API can't declare in no one's name, nor give a user's triggers the organization's access.

// RepositoryGitHub is what declaring a repository asks GitHub, with the App's read-only token. via is the owner whose
// installation answers (its own placeholder, step 14c); "" is the catalog's (the plain placeholder).
type RepositoryGitHub interface {
	// Installed finds a repository among those the App reaches, and spells it as GitHub does.
	Installed(ctx context.Context, via, repository string) (fullName string, ok bool, err error)
	// PermissionOf is an account's permission on a repository: admin, write, read or none.
	PermissionOf(ctx context.Context, via, owner, repo string, githubID int64) (string, error)
	// Reached are the owner's repositories the App reaches, as owner/repo, without the archived ones.
	Reached(ctx context.Context, via, owner string) ([]string, error)
}

// Repositories is the setting of these operations; nil where repositories can't be declared through the API.
type Repositories struct {
	GitHub RepositoryGitHub
	// Profiles are those triggers may use here (the chart's: controller.profiles and its own triggers'), for a
	// configuration before format version 5; from it, the Profiles that say so (agent.Config.TriggerProfiles).
	Profiles []string
}

// GatewayGitHub asks GitHub through the egress gateway, as an agent does: with a placeholder, which angband-authz
// replaces by the App's token. The CA is read at each use: it's rotated, and may come after the API started.
type GatewayGitHub struct {
	URL     string // https://api.github.com
	Token   string // a placeholder
	Gateway string // host:port
	CAFile  string
}

func (g GatewayGitHub) with(via string, f func(*controller.GitHub) error) error {
	c, err := controller.GatewayClient(g.Gateway, g.CAFile)
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	c.Timeout = 15 * time.Second
	return f(&controller.GitHub{BaseURL: g.URL, Token: agent.OwnerPlaceholder(g.Token, via), HTTP: c})
}

func (g GatewayGitHub) Installed(ctx context.Context, via, repository string) (name string, ok bool, err error) {
	err = g.with(via, func(c *controller.GitHub) (err error) { name, ok, err = c.Installed(ctx, repository); return })
	return
}

func (g GatewayGitHub) PermissionOf(ctx context.Context, via, owner, repo string, id int64) (p string, err error) {
	err = g.with(via, func(c *controller.GitHub) (err error) { p, err = c.PermissionOf(ctx, owner, repo, id); return })
	return
}

func (g GatewayGitHub) Reached(ctx context.Context, via, owner string) (l []string, err error) {
	err = g.with(via, func(c *controller.GitHub) (err error) { l, err = c.Reached(ctx, owner); return })
	return
}

// maxObjectName is Kubernetes' limit on a Repository's name.
const maxObjectName = 253

func bad(format string, a ...any) *Problem {
	return &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: fmt.Sprintf(format, a...)}
}

func forbidden(format string, a ...any) *Problem {
	return &Problem{Status: http.StatusForbidden, Code: gen.Forbidden, Detail: fmt.Sprintf(format, a...)}
}

func conflict(format string, a ...any) *Problem {
	return &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: fmt.Sprintf(format, a...)}
}

func (s *Server) ownRepositories() dynamic.ResourceInterface {
	return s.OwnDyn.Resource(v1alpha1.RepositoryResource)
}

// isAdmin says whether the caller is an Angband admin for repositories. Kubernetes' RBAC is who knows.
func (s *Server) isAdmin(ctx context.Context) (bool, error) {
	r, err := sessionOf(ctx).agents.KC.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authzv1.SelfSubjectAccessReview{
		Spec: authzv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authzv1.ResourceAttributes{
			Group: v1alpha1.GroupVersion.Group, Resource: v1alpha1.RepositoryResource.Resource, Verb: "update"}}}, metav1.CreateOptions{})
	if err != nil {
		return false, err
	}
	return r.Status.Allowed, nil
}

// ownFailure is an error of the API's own rights, never "you may not". What Kubernetes found wrong in the object's
// fields is the caller's.
func (s *Server) ownFailure(what string, err error) error {
	var st apierrors.APIStatus
	if apierrors.IsInvalid(err) && errors.As(err, &st) && st.Status().Details != nil {
		var msgs []string
		for _, c := range st.Status().Details.Causes {
			if strings.HasPrefix(c.Field, "spec.") {
				msgs = append(msgs, strings.TrimPrefix(c.Field, "spec.")+": "+c.Message)
			}
		}
		if len(msgs) > 0 {
			return bad("%s", strings.Join(msgs, "; "))
		}
	}
	s.Log.Error("repositories: "+what, "err", err)
	return &Problem{Status: http.StatusInternalServerError, Code: gen.Internal, Detail: "angband-api failed: see its logs"}
}

// triggersOf are the triggers asked for, checked against the cluster as angband-users will. Only an admin's may run
// with the organization's access: anyone who may label issues would spend it.
func (s *Server) triggersOf(ctx context.Context, profile *string, ts []gen.RepositoryTrigger, admin bool) (v1alpha1.RepositorySpec, error) {
	var spec v1alpha1.RepositorySpec
	ac := sessionOf(ctx).agents
	agents, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return spec, err
	}
	allowed := agents.TriggerProfiles(s.Repositories.Profiles)
	if profile != nil {
		spec.Profile = *profile
	}
	seen := map[string]bool{}
	for _, t := range ts {
		x := v1alpha1.RepositoryTrigger{Label: t.Label, Command: t.Command, RunAs: v1alpha1.RunAsLabeller}
		if t.Profile != nil {
			x.Profile = *t.Profile
		}
		if t.RunAs != nil {
			if !t.RunAs.Valid() {
				return spec, bad("trigger %s: runAs %q: labeller, federated or labeller-or-federated", t.Label, *t.RunAs)
			}
			x.RunAs = v1alpha1.RunAs(*t.RunAs)
		}
		switch {
		case strings.TrimSpace(t.Label) == "":
			return spec, bad("a trigger needs a label")
		case seen[t.Label]:
			return spec, bad("trigger %s: twice", t.Label)
		case len(t.Command) == 0:
			return spec, bad("trigger %s: a command is required", t.Label)
		case x.Profile == "" && spec.Profile == "":
			return spec, bad("trigger %s: a profile is required: %s", t.Label, strings.Join(allowed, ", "))
		case x.RunAs != v1alpha1.RunAsLabeller && !admin:
			return spec, forbidden("trigger %s: runAs %s: only an Angband admin may declare it (yours run as the labeller, on their own choices)", t.Label, x.RunAs)
		}
		seen[t.Label] = true
		spec.Triggers = append(spec.Triggers, x)
	}
	parsed, err := trigger.Of(&spec)
	if err == nil {
		err = trigger.Check(parsed, agents, allowed)
	}
	if err != nil {
		return spec, bad("%s", err)
	}
	return spec, nil
}

func (s *Server) canDeclare() error {
	if s.Repositories == nil {
		return forbidden("repositories aren't declared here through the API: ask an admin")
	}
	return nil
}

func repositoryObject(o *unstructured.Unstructured) (*v1alpha1.Repository, error) {
	var r v1alpha1.Repository
	return &r, runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &r)
}

// declaredOf is a Repository as the API says it.
func (s *Server) declaredOf(r *v1alpha1.Repository) gen.DeclaredRepository {
	out := gen.DeclaredRepository{Repository: r.Spec.Repository, Triggers: []gen.RepositoryTrigger{}, State: gen.DeclaredRepositoryStatePreparing, Running: []int{},
		CreatedAt: r.CreationTimestamp.UTC()}
	if r.Spec.Profile != "" {
		out.Profile = &r.Spec.Profile
	}
	if r.Spec.DeclaredBy != "" {
		by := r.Spec.DeclaredBy // a user whose User is gone: their id
		if u, ok := s.Users.Find(by); ok {
			by = u.GitHub
		}
		out.DeclaredBy = &by
	}
	for _, n := range r.Status.Running {
		out.Running = append(out.Running, int(n))
	}
	for _, t := range r.Spec.Triggers {
		x := gen.RepositoryTrigger{Label: t.Label, Command: t.Command, RunAs: ptr(gen.TriggerRunAs(cmp.Or(t.RunAs, v1alpha1.RunAsLabeller)))}
		if t.Profile != "" {
			x.Profile = ptr(t.Profile)
		}
		out.Triggers = append(out.Triggers, x)
	}
	c := meta.FindStatusCondition(r.Status.Conditions, "Ready")
	if c == nil || c.ObservedGeneration != r.Generation {
		return out
	}
	switch c.Reason {
	case v1alpha1.ReasonWatched:
		out.State = gen.DeclaredRepositoryStateWatched
	case v1alpha1.ReasonNoTriggers:
		out.State = gen.DeclaredRepositoryStateIdle
	case v1alpha1.ReasonWaitingForGrant:
	default:
		out.State, out.Detail = gen.DeclaredRepositoryStateRefused, ptr(c.Message)
	}
	return out
}

// ListRepositories is every declared repository: any user may label its issues.
func (s *Server) ListRepositories(ctx context.Context, _ gen.ListRepositoriesRequestObject) (gen.ListRepositoriesResponseObject, error) {
	if err := s.canDeclare(); err != nil {
		return nil, err
	}
	out := gen.ListRepositories200JSONResponse{Repositories: []gen.DeclaredRepository{}}
	l, err := s.ownRepositories().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, s.ownFailure("list", err)
	}
	for i := range l.Items {
		r, err := repositoryObject(&l.Items[i])
		if err != nil {
			return nil, err
		}
		out.Repositories = append(out.Repositories, s.declaredOf(r))
	}
	slices.SortFunc(out.Repositories, func(a, b gen.DeclaredRepository) int {
		return cmp.Compare(strings.ToLower(a.Repository), strings.ToLower(b.Repository))
	})
	return out, nil
}

// nameable refuses what can't be a declared repository's name, before anything is asked.
func nameable(repository string) error {
	if _, _, err := agent.ParseRepo(repository); err != nil {
		return err
	}
	if len(repository) > maxObjectName/2 { // each _ of its name is two characters
		return bad("%s: too long", repository)
	}
	return nil
}

// declarable checks that the caller may declare a repository now, and returns it as GitHub spells it: GitHub says
// they're its admin, and nobody declared it. RepositoryAccess answers with it too.
func (s *Server) declarable(ctx context.Context, repository string) (string, error) {
	full, err := s.onGitHub(ctx, repository, "admin")
	if err != nil {
		return "", err
	}
	switch _, err := s.ownRepositories().Get(ctx, v1alpha1.RepositoryName(full), metav1.GetOptions{}); {
	case err == nil:
		return "", declaredAlready(full)
	case !apierrors.IsNotFound(err):
		return "", s.ownFailure("get", err)
	}
	return full, nil
}

func declaredAlready(repository string) error { return conflict("%s is declared already", repository) }

// DeclareRepository declares a repository in the caller's name, once GitHub said they're its admin.
func (s *Server) DeclareRepository(ctx context.Context, req gen.DeclareRepositoryRequestObject) (gen.DeclareRepositoryResponseObject, error) {
	if err := s.canDeclare(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, bad("a repository is required")
	}
	if err := nameable(req.Body.Repository); err != nil {
		return nil, err
	}
	admin, err := s.isAdmin(ctx)
	if err != nil {
		return nil, err
	}
	spec, err := s.triggersOf(ctx, req.Body.Profile, req.Body.Triggers, admin)
	if err != nil {
		return nil, err
	}
	if spec.Repository, err = s.declarable(ctx, req.Body.Repository); err != nil {
		return nil, err
	}
	ss := sessionOf(ctx)
	spec.DeclaredBy = ss.user.ID
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&spec)
	if err != nil {
		return nil, err
	}
	o, err := s.ownRepositories().Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "Repository",
		"metadata": map[string]any{"name": v1alpha1.RepositoryName(spec.Repository)}, "spec": m}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) { // since declarable looked
		return nil, declaredAlready(spec.Repository)
	}
	if err != nil {
		return nil, s.ownFailure("declare", err)
	}
	s.Log.Info("repository declared", "repository", spec.Repository, "by", ss.user.ID, "triggers", len(spec.Triggers))
	r, err := repositoryObject(o)
	if err != nil {
		return nil, err
	}
	return gen.DeclareRepository201JSONResponse(s.declaredOf(r)), nil
}

// changeable finds a declared repository the caller may change, and the client to change it with: the API's own for
// who declared it, the caller's for an admin.
func (s *Server) changeable(ctx context.Context, owner, repo string) (*unstructured.Unstructured, *v1alpha1.Repository, dynamic.ResourceInterface, bool, error) {
	fail := func(err error) (*unstructured.Unstructured, *v1alpha1.Repository, dynamic.ResourceInterface, bool, error) {
		return nil, nil, nil, false, err
	}
	if err := s.canDeclare(); err != nil {
		return fail(err)
	}
	full := owner + "/" + repo
	if _, _, err := agent.ParseRepo(full); err != nil {
		return fail(err)
	}
	o, err := s.ownRepositories().Get(ctx, v1alpha1.RepositoryName(full), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return fail(&Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: full + " isn't declared"})
	}
	if err != nil {
		return fail(s.ownFailure("get", err))
	}
	r, err := repositoryObject(o)
	if err != nil {
		return fail(err)
	}
	admin, err := s.isAdmin(ctx)
	if err != nil {
		return fail(err)
	}
	ss := sessionOf(ctx)
	switch {
	case !admin && r.Spec.DeclaredBy != ss.user.ID:
		return fail(forbidden("%s isn't yours to change: who declared it can, or an Angband admin", r.Spec.Repository))
	case r.Spec.DeclaredBy == "":
		return fail(conflict("%s comes from Angband's configuration: change it there", r.Spec.Repository))
	case admin:
		return o, r, ss.agents.Dyn.Resource(v1alpha1.RepositoryResource), true, nil
	}
	return o, r, s.ownRepositories(), false, nil
}

// going refuses what takes the controller's access to a repository away while one of its runs is going. The caller's write
// must name the version that was read: the controller says a run is going before it starts it.
func going(r *v1alpha1.Repository) error {
	if len(r.Status.Running) == 0 {
		return nil
	}
	var issues []string
	for _, n := range r.Status.Running {
		issues = append(issues, fmt.Sprintf("#%d", n))
	}
	return conflict("%s has a run going (issue %s): try again once its end is on the issue", r.Spec.Repository, strings.Join(issues, ", "))
}

// UpdateRepository replaces a repository's profile and triggers. GitHub is asked again about who declared it: they may
// have left the repository since.
func (s *Server) UpdateRepository(ctx context.Context, req gen.UpdateRepositoryRequestObject) (gen.UpdateRepositoryResponseObject, error) {
	if req.Body == nil {
		return nil, bad("triggers are required")
	}
	o, r, client, admin, err := s.changeable(ctx, req.Owner, req.Repo)
	if err != nil {
		return nil, err
	}
	spec, err := s.triggersOf(ctx, req.Body.Profile, req.Body.Triggers, admin)
	if err != nil {
		return nil, err
	}
	if admin { // needs no access on GitHub, but the organization, as anyone
		org, _, _ := strings.Cut(r.Spec.Repository, "/")
		err = mayWorkIn(sessionOf(ctx).user, org)
	} else {
		_, err = s.onGitHub(ctx, r.Spec.Repository, "admin")
	}
	if err != nil {
		return nil, err
	}
	if len(spec.Triggers) == 0 && len(r.Spec.Triggers) > 0 {
		if err := going(r); err != nil {
			return nil, err
		}
	}
	spec.Repository, spec.DeclaredBy = r.Spec.Repository, r.Spec.DeclaredBy
	if o.Object["spec"], err = runtime.DefaultUnstructuredConverter.ToUnstructured(&spec); err != nil {
		return nil, err
	}
	o, err = client.Update(ctx, o, metav1.UpdateOptions{})
	switch {
	case apierrors.IsConflict(err):
		return nil, conflict("%s changed meanwhile: look again", spec.Repository)
	case err != nil:
		return nil, s.ownFailure("change", err)
	}
	s.Log.Info("repository changed", "repository", spec.Repository, "by", sessionOf(ctx).user.ID, "triggers", len(spec.Triggers))
	if r, err = repositoryObject(o); err != nil {
		return nil, err
	}
	return gen.UpdateRepository200JSONResponse(s.declaredOf(r)), nil
}

// RemoveRepository removes a declared repository, unless one of its runs is going.
func (s *Server) RemoveRepository(ctx context.Context, req gen.RemoveRepositoryRequestObject) (gen.RemoveRepositoryResponseObject, error) {
	o, r, client, _, err := s.changeable(ctx, req.Owner, req.Repo)
	if err != nil {
		return nil, err
	}
	if err := going(r); err != nil {
		return nil, err
	}
	// As it was read: not one someone else declared meanwhile, nor one whose run just started.
	uid, version := o.GetUID(), o.GetResourceVersion()
	err = client.Delete(ctx, o.GetName(), metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}})
	switch {
	case apierrors.IsConflict(err):
		return nil, conflict("%s changed meanwhile: look again", r.Spec.Repository)
	case err != nil && !apierrors.IsNotFound(err):
		return nil, s.ownFailure("remove", err)
	}
	s.Log.Info("repository removed", "repository", r.Spec.Repository, "by", sessionOf(ctx).user.ID)
	return gen.RemoveRepository204Response{}, nil
}
