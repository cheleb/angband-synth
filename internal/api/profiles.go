package api

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Catalog is angband-authz's catalog, a ConfigMap whose key grants.yaml names the secrets: angband-api reads the names
// only, for GET /providers and to say which secret a profile can't have.
type Catalog struct {
	Namespace, Name string
}

// profileOf is a profile as the API says it: what it leaves to the cluster is filled in, and named in clusterDefaults.
func (s *Server) profileOf(cfg *agent.Config, name string, p agent.Profile) gen.Profile {
	defaults := []gen.ProfileClusterDefaults{} // never nil: empty says it sets both
	if p.Harness == "" {
		defaults = append(defaults, gen.ProfileClusterDefaultsHarness)
	}
	if p.Image == "" {
		defaults = append(defaults, gen.ProfileClusterDefaultsImage)
	}
	size := cfg.Workspace.Size
	if p.Workspace != nil && p.Workspace.Size != "" {
		size = p.Workspace.Size
	} else {
		defaults = append(defaults, gen.ProfileClusterDefaultsWorkspaceSize)
	}
	image, err := cfg.ImageOf(p)
	if err != nil {
		image = p.Image // its harness is gone, or has no image: listed all the same, and refused at the start
	}
	creds, _ := cfg.CredentialsOf(p) // none when its harness is gone
	out := gen.Profile{Name: name, Harness: ptr(cmp.Or(p.Harness, agent.DefaultHarness)), Credentials: ptr(sortedKeys(creds)), Image: image, Secrets: orEmpty(p.Secrets), Hosts: orEmpty(p.Hosts),
		WorkspaceSize: size, ClusterDefaults: &defaults, Triggers: ptr(p.Triggers)}
	if len(p.RepoScoped) > 0 {
		out.RepositoryScoped = ptr(slices.Clone(p.RepoScoped))
	}
	if len(p.Env) > 0 {
		env := []gen.ProfileEnv{}
		for _, k := range slices.Sorted(maps.Keys(p.Env)) {
			env = append(env, gen.ProfileEnv{Name: k, Placeholder: p.Env[k]})
		}
		out.Env = &env
	}
	if p.DeclaredBy != "" {
		by := p.DeclaredBy // an admin whose User is gone: their id
		if u, ok := s.Users.Find(by); ok {
			by = u.GitHub
		}
		out.DeclaredBy = &by
	}
	return out
}

// ListProfiles is the profiles, as the user's namespace's configuration says them (the Profile objects).
func (s *Server) ListProfiles(ctx context.Context, _ gen.ListProfilesRequestObject) (gen.ListProfilesResponseObject, error) {
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return nil, err
	}
	out := gen.ListProfiles200JSONResponse{Default: agent.DefaultProfile, Profiles: []gen.Profile{}}
	for _, n := range sortedKeys(cfg.Profiles) {
		out.Profiles = append(out.Profiles, s.profileOf(cfg, n, cfg.Profiles[n]))
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// ListProviders is what a profile may choose from: the providers' hosts and the harnesses (the agents' configuration's), and
// the catalog's secrets when they can be read.
func (s *Server) ListProviders(ctx context.Context, _ gen.ListProvidersRequestObject) (gen.ListProvidersResponseObject, error) {
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return nil, err
	}
	out := gen.ListProviders200JSONResponse{Hosts: slices.Sorted(slices.Values(orEmpty(cfg.Hosts)))}
	harnesses := []gen.Harness{}
	for _, h := range cfg.HarnessNames() {
		creds, err := cfg.CredentialsOf(agent.Profile{Harness: h})
		if err != nil {
			return nil, err
		}
		harnesses = append(harnesses, gen.Harness{Name: h, Default: ptr(h == agent.DefaultHarness), Credentials: sortedKeys(creds)})
	}
	out.Harnesses = &harnesses
	if names, ok := s.catalogSecrets(ctx); ok {
		out.Secrets = &names
	}
	return out, nil
}

// catalogSecrets are the catalog's secrets, by name; false when there's no catalog to read, or it can't be.
func (s *Server) catalogSecrets(ctx context.Context) ([]string, bool) {
	if s.Catalog == nil {
		return nil, false
	}
	cm, err := s.Own.CoreV1().ConfigMaps(s.Catalog.Namespace).Get(ctx, s.Catalog.Name, metav1.GetOptions{})
	if err != nil {
		s.Log.Warn("the catalog: not read", "configmap", s.Catalog.Namespace+"/"+s.Catalog.Name, "err", err)
		return nil, false
	}
	var c struct {
		Secrets map[string]any `json:"secrets"`
	}
	if err := yaml.Unmarshal([]byte(cm.Data["grants.yaml"]), &c); err != nil {
		s.Log.Warn("the catalog: not read", "err", err)
		return nil, false
	}
	return sortedKeys(c.Secrets), true
}

// usedBy are the repositories whose triggers use a profile: theirs, or the repository's when they name none.
func (s *Server) usedBy(ctx context.Context, profile string) ([]string, error) {
	l, err := s.ownRepositories().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, s.ownFailure("list", err)
	}
	var out []string
	for i := range l.Items {
		r, err := repositoryObject(&l.Items[i])
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(r.Spec.Triggers, func(t v1alpha1.RepositoryTrigger) bool { return cmp.Or(t.Profile, r.Spec.Profile) == profile }) {
			out = append(out, r.Spec.Repository)
		}
	}
	slices.Sort(out)
	return out, nil
}

// declaredProfile is the Profile spec asked for, checked as the cluster will: its schema and admission policy say the
// same, for kubectl too, but not in these words.
func (s *Server) declaredProfile(ctx context.Context, cfg *agent.Config, d *gen.ProfileDeclaration) (v1alpha1.ProfileSpec, error) {
	spec := v1alpha1.ProfileSpec{Hosts: d.Hosts, DeclaredBy: sessionOf(ctx).user.ID}
	if d.Harness != nil {
		spec.Harness = *d.Harness
	}
	if d.Image != nil {
		spec.Image = strings.TrimSpace(*d.Image)
	}
	if d.Secrets != nil {
		spec.Secrets = *d.Secrets
	}
	if d.RepositoryScoped != nil {
		spec.RepoScoped = *d.RepositoryScoped
	}
	if d.Triggers != nil {
		spec.Triggers = *d.Triggers
	}
	if d.WorkspaceSize != nil && *d.WorkspaceSize != "" {
		spec.Workspace = &v1alpha1.ProfileWorkspace{Size: *d.WorkspaceSize}
	}
	if d.Env != nil {
		for _, e := range *d.Env {
			spec.Env = append(spec.Env, v1alpha1.ProfileEnv{Name: e.Name, Placeholder: e.Placeholder})
		}
	}
	if bad := slices.DeleteFunc(slices.Clone(spec.Hosts), func(h string) bool { return slices.Contains(cfg.Hosts, h) }); len(bad) > 0 {
		return spec, badProfile("hosts: %s is no provider's (they are %s)", strings.Join(bad, ", "), strings.Join(cfg.Hosts, ", "))
	}
	if catalog, ok := s.catalogSecrets(ctx); ok {
		if bad := slices.DeleteFunc(slices.Clone(spec.Secrets), func(x string) bool { return slices.Contains(catalog, x) }); len(bad) > 0 {
			return spec, badProfile("secrets: %s isn't in the catalog", strings.Join(bad, ", "))
		}
	}
	// A GitHub App secret reaches the agent's repository only (decision 33): angband-authz refuses it unscoped.
	if apps, ok := s.catalogPermissions(ctx); ok {
		if i := slices.IndexFunc(spec.Secrets, func(x string) bool { _, app := apps[x]; return app && !slices.Contains(spec.RepoScoped, x) }); i >= 0 {
			return spec, badProfile("%s is a GitHub App secret: scope it to the agent's repository (repositoryScoped)", spec.Secrets[i])
		}
	}
	if spec.Triggers {
		personal := append([]string{"CLAUDE_OAUTH"}, s.Config.Get().PersonalSecrets...)
		if i := slices.IndexFunc(spec.Secrets, func(x string) bool { return slices.Contains(personal, x) }); i >= 0 {
			return spec, badProfile("%s is a person's secret: a profile triggers may use holds none (runs are unattended)", spec.Secrets[i])
		}
	}
	if err := cfg.CheckProfile(agent.ProfileOf(&v1alpha1.Profile{Spec: spec})); err != nil {
		return spec, badProfile("%s", err)
	}
	if err := cfg.CheckImage(ctx, sessionOf(ctx).agents.Dyn, agent.ProfileOf(&v1alpha1.Profile{Spec: spec})); err != nil {
		return spec, err // a refusal says why, for people
	}
	return spec, nil
}

func badProfile(format string, a ...any) *Problem {
	return &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: fmt.Sprintf(format, a...)}
}

// profileFailure is a write's error, in words: Kubernetes decides who's an admin, and what a profile may hold.
func (s *Server) profileFailure(name string, err error) error {
	switch {
	case apierrors.IsForbidden(err):
		s.Log.Info("forbidden", "profile", name, "err", err)
		return forbidden("only an Angband admin declares or removes a profile")
	case apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		return conflict("profile %s changed meanwhile: look again", name)
	case apierrors.IsInvalid(err):
		msg := err.Error()
		if i := strings.LastIndex(msg, "denied request: "); i >= 0 {
			msg = msg[i+len("denied request: "):]
		}
		return badProfile("%s", msg)
	}
	return err
}

// DeclareProfile declares a profile, or replaces one that was declared: as the admin asking, who becomes its declarer.
func (s *Server) DeclareProfile(ctx context.Context, req gen.DeclareProfileRequestObject) (gen.DeclareProfileResponseObject, error) {
	if req.Body == nil {
		return nil, badProfile("a profile needs hosts")
	}
	ss := sessionOf(ctx)
	cfg, err := agent.LoadConfig(ctx, ss.agents.KC, ss.agents.Dyn, ss.agents.Namespace)
	if err != nil {
		return nil, err
	}
	old, exists := cfg.Profiles[req.Profile]
	if exists && old.DeclaredBy == "" {
		return nil, conflict("profile %s comes from Angband's configuration: change it there", req.Profile)
	}
	spec, err := s.declaredProfile(ctx, cfg, req.Body)
	if err != nil {
		return nil, err
	}
	if exists && old.Triggers && !spec.Triggers {
		if err := s.stillUsed(ctx, req.Profile, "no longer usable by triggers"); err != nil {
			return nil, err
		}
	}
	profiles := ss.agents.Dyn.Resource(v1alpha1.ProfileResource)
	body, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&spec)
	if err != nil {
		return nil, err
	}
	o, err := profiles.Get(ctx, req.Profile, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		o = &unstructured.Unstructured{Object: map[string]any{"apiVersion": v1alpha1.GroupVersion.String(), "kind": "Profile",
			"metadata": map[string]any{"name": req.Profile}, "spec": body}}
		o, err = profiles.Create(ctx, o, metav1.CreateOptions{})
	case err == nil:
		// As it was read: one that came from the configuration meanwhile isn't replaced (the policy says so too).
		if by, _, _ := unstructured.NestedString(o.Object, "spec", "declaredBy"); by == "" {
			return nil, conflict("profile %s comes from Angband's configuration: change it there", req.Profile)
		}
		o.Object["spec"] = body
		o, err = profiles.Update(ctx, o, metav1.UpdateOptions{})
	}
	if err != nil {
		return nil, s.profileFailure(req.Profile, err)
	}
	var x v1alpha1.Profile
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &x); err != nil {
		return nil, err
	}
	s.Log.Info("profile declared", "profile", req.Profile, "by", ss.user.ID, "replaced", exists, "triggers", spec.Triggers)
	return gen.DeclareProfile200JSONResponse(s.profileOf(cfg, req.Profile, agent.ProfileOf(&x))), nil
}

// stillUsed refuses a change while a repository's trigger names the profile.
func (s *Server) stillUsed(ctx context.Context, profile, what string) error {
	used, err := s.usedBy(ctx, profile)
	if err != nil {
		return err
	}
	if len(used) > 0 {
		return conflict("profile %s can't be %s: the triggers of %s use it; change them first", profile, what, strings.Join(used, ", "))
	}
	return nil
}

// RemoveProfile removes a declared profile; agents running with it keep their grant until it ends.
func (s *Server) RemoveProfile(ctx context.Context, req gen.RemoveProfileRequestObject) (gen.RemoveProfileResponseObject, error) {
	ss := sessionOf(ctx)
	profiles := ss.agents.Dyn.Resource(v1alpha1.ProfileResource)
	o, err := profiles.Get(ctx, req.Profile, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "no profile " + req.Profile}
	}
	if err != nil {
		return nil, err
	}
	if by, _, _ := unstructured.NestedString(o.Object, "spec", "declaredBy"); by == "" {
		return nil, conflict("profile %s comes from Angband's configuration: remove it there", req.Profile)
	}
	if err := s.stillUsed(ctx, req.Profile, "removed"); err != nil {
		return nil, err
	}
	uid, version := o.GetUID(), o.GetResourceVersion()
	err = profiles.Delete(ctx, req.Profile, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, s.profileFailure(req.Profile, err)
	}
	s.Log.Info("profile removed", "profile", req.Profile, "by", ss.user.ID)
	return gen.RemoveProfile204Response{}, nil
}
