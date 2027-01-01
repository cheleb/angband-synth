package authz

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// The CRD generated from api/v1alpha1 must behave like the spike's hand-written one. Both are installed in a real
// API server (envtest) in turn, and the same table of AgentGrants is submitted to each. Running the table against
// the spike's CRD is the control: it proves each rejection comes from a rule both CRDs have.
//
// Needs the envtest binaries: KUBEBUILDER_ASSETS (the Makefile sets it). Skipped without them, except in CI.

type crdCase struct {
	name   string
	obj    func() map[string]any // the object; metadata.name defaults to "agent-1"
	accept bool
}

func validGrant() map[string]any {
	return map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
		"metadata": map[string]any{"name": "agent-1", "namespace": "default"},
		"spec": map[string]any{
			"secrets":   []any{"GITHUB_APP_RO", "ANTHROPIC_API_KEY"},
			"hosts":     []any{"api.github.com", "*.example.com"},
			"expiresAt": "2030-01-01T00:00:00Z",
			"scopes":    map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []any{"repo-1", "repo.2_x"}}},
		},
	}
}

// with returns validGrant() changed by f.
func with(f func(o, spec map[string]any)) func() map[string]any {
	return func() map[string]any {
		o := validGrant()
		f(o, o["spec"].(map[string]any))
		return o
	}
}

func strs(prefix string, n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, i)
	}
	return out
}

var crdCases = []crdCase{
	{"valid, full", validGrant, true},
	{"valid, no secrets", with(func(_, s map[string]any) { s["secrets"] = []any{}; delete(s, "scopes") }), true},
	{"valid, minimal", with(func(_, s map[string]any) { delete(s, "scopes"); delete(s, "expiresAt") }), true},
	{"valid, 32 secrets", with(func(_, s map[string]any) { s["secrets"] = strs("S", 32); delete(s, "scopes") }), true},
	{"name not a DNS label (a subdomain)", with(func(o, _ map[string]any) { o["metadata"].(map[string]any)["name"] = "agent.one" }), false},
	{"name longer than 63", with(func(o, _ map[string]any) { o["metadata"].(map[string]any)["name"] = strings.Repeat("a", 64) }), false},
	{"no spec", with(func(o, _ map[string]any) { delete(o, "spec") }), false},
	{"no secrets field", with(func(_, s map[string]any) { delete(s, "secrets"); delete(s, "scopes") }), false},
	{"lower-case secret", with(func(_, s map[string]any) { s["secrets"] = []any{"github_token"}; delete(s, "scopes") }), false},
	{"secret name too long", with(func(_, s map[string]any) { s["secrets"] = []any{"S" + strings.Repeat("A", 63)}; delete(s, "scopes") }), false},
	{"33 secrets", with(func(_, s map[string]any) { s["secrets"] = strs("S", 33); delete(s, "scopes") }), false},
	{"duplicate secret", with(func(_, s map[string]any) { s["secrets"] = []any{"A", "A"}; delete(s, "scopes") }), false},
	{"no hosts field", with(func(_, s map[string]any) { delete(s, "hosts") }), false},
	{"empty hosts", with(func(_, s map[string]any) { s["hosts"] = []any{} }), false},
	{"host with a scheme", with(func(_, s map[string]any) { s["hosts"] = []any{"https://api.github.com"} }), false},
	{"host with a port", with(func(_, s map[string]any) { s["hosts"] = []any{"api.github.com:443"} }), false},
	{"host with a path", with(func(_, s map[string]any) { s["hosts"] = []any{"api.github.com/x"} }), false},
	{"upper-case host", with(func(_, s map[string]any) { s["hosts"] = []any{"API.github.com"} }), false},
	{"wildcard in the middle", with(func(_, s map[string]any) { s["hosts"] = []any{"api.*.com"} }), false},
	{"33 hosts", with(func(_, s map[string]any) {
		h := strs("h", 33)
		for i := range h {
			h[i] = h[i].(string) + ".io"
		}
		s["hosts"] = h
	}), false},
	{"bad expiresAt", with(func(_, s map[string]any) { s["expiresAt"] = "tomorrow" }), false},
	{"scope for an ungranted secret", with(func(_, s map[string]any) {
		s["scopes"] = map[string]any{"GITHUB_APP_RW": map[string]any{"repositories": []any{"r"}}}
	}), false},
	{"scope without repositories", with(func(_, s map[string]any) {
		s["scopes"] = map[string]any{"GITHUB_APP_RO": map[string]any{}}
	}), false},
	{"scope with no repository", with(func(_, s map[string]any) {
		s["scopes"] = map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []any{}}}
	}), false},
	// owner/repo (one slash) is the generated CRD's since step 14a, not the spike's: TestCRDFullNames.
	{"repository with two slashes", with(func(_, s map[string]any) {
		s["scopes"] = map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []any{"owner/repo/x"}}}
	}), false},
	{"33 repositories", with(func(_, s map[string]any) {
		s["scopes"] = map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": strs("r", 33)}}
	}), false},
}

func repoRoot(t *testing.T) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func startAPIServer(t *testing.T, crdPath string) dynamic.Interface {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the CRD tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	env := &envtest.Environment{
		CRDInstallOptions:     envtest.CRDInstallOptions{Paths: []string{crdPath}},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return dyn
}

func TestCRDValidation(t *testing.T) {
	root := repoRoot(t)
	crds := []struct{ name, path string }{
		{"generated", filepath.Join(root, "deploy", "crds", "angband.io_agentgrants.yaml")},
		{"spike (control)", filepath.Join(root, "spike", "secret-injection", "manifests", "05-agentgrant-crd.yaml")},
	}
	results := map[string]map[string]bool{}
	for _, crd := range crds {
		t.Run(crd.name, func(t *testing.T) {
			dyn := startAPIServer(t, crd.path)
			res := dyn.Resource(AgentGrantGVR).Namespace("default")
			results[crd.name] = map[string]bool{}
			for _, c := range crdCases {
				_, err := res.Create(context.Background(), &unstructured.Unstructured{Object: c.obj()},
					metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
				accepted := err == nil
				results[crd.name][c.name] = accepted
				switch {
				case accepted != c.accept:
					t.Errorf("%s: accepted=%v, want %v (err: %v)", c.name, accepted, c.accept, err)
				case err != nil && !apierrors.IsInvalid(err) && !apierrors.IsBadRequest(err):
					t.Errorf("%s: rejected for the wrong reason: %v", c.name, err)
				}
			}
		})
	}
	g, s := results["generated"], results["spike (control)"]
	if len(g) != len(crdCases) || len(s) != len(crdCases) {
		return // a run was skipped or failed early
	}
	for _, c := range crdCases {
		if g[c.name] != s[c.name] {
			t.Errorf("%s: generated CRD accepted=%v, spike CRD accepted=%v", c.name, g[c.name], s[c.name])
		}
	}
}

// The status writer's condition passes the generated CRD's stricter (metav1.Condition) status schema,
// for an accepted grant and for a rejected one.
func TestCRDStatusWrite(t *testing.T) {
	dyn := startAPIServer(t, filepath.Join(repoRoot(t), "deploy", "crds", "angband.io_agentgrants.yaml"))
	res := dyn.Resource(AgentGrantGVR).Namespace("default")
	ctx := context.Background()

	p, err := ParseGrants([]byte(`secrets:
  ANTHROPIC_API_KEY: {placeholder: ANGBAND_PH_ANTHROPIC_API_KEY, hosts: [api.anthropic.com], surfaces: [x-api-key]}
`), func(string) (string, error) { return "v", nil }, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	w := &StatusWriter{Dyn: dyn, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Policy: func() *Policy { return p }, Now: time.Now}

	for name, want := range map[string][2]string{
		"good": {"True", ReasonValid},
		"bad":  {"False", ReasonUnknownSecret},
	} {
		o := validGrant()
		o["metadata"].(map[string]any)["name"] = name
		spec := o["spec"].(map[string]any)
		delete(spec, "scopes")
		spec["secrets"] = []any{"ANTHROPIC_API_KEY"}
		if name == "bad" {
			spec["secrets"] = []any{"NOT_IN_CATALOG"}
		}
		created, err := res.Create(ctx, &unstructured.Unstructured{Object: o}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		w.Sync(created)
		got, err := res.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		c := acceptedCondition(got)
		if c["status"] != want[0] || c["reason"] != want[1] {
			t.Errorf("%s: condition %v, want status %s reason %s (was the status write rejected?)", name, c, want[0], want[1])
		}
	}
}

// Several organizations (plans/several-organizations.md, step 14a): a scope may name owner/repo (decision 5), and a
// GitHubInstallation is named after its owner, which never changes; angband-authz's status write passes its schema.
func TestCRDFullNames(t *testing.T) {
	root := repoRoot(t)
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		filepath.Join(root, "deploy", "crds", "angband.io_agentgrants.yaml"),
		filepath.Join(root, "deploy", "crds", "angband.io_githubinstallations.yaml")}}, ErrorIfCRDPathMissing: true}
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the CRD tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dry := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
	grants := dyn.Resource(AgentGrantGVR).Namespace("default")
	for repo, ok := range map[string]bool{"org-b/repo": true, "Org-B/repo.x": true, "repo": true, "/repo": false,
		"-org/repo": false, "org-/repo": false, "org_b/repo": false, strings.Repeat("o", 39) + "/" + strings.Repeat("r", 100): true} {
		g := with(func(_, s map[string]any) {
			s["scopes"] = map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []any{repo}}}
		})()
		if _, err := grants.Create(ctx, &unstructured.Unstructured{Object: g}, dry); (err == nil) != ok {
			t.Errorf("scope %q: accepted=%v, want %v (%v)", repo, err == nil, ok, err)
		}
	}
	installs := dyn.Resource(v1alpha1.GitHubInstallationResource)
	inst := func(name, owner, id string) *unstructured.Unstructured {
		spec := map[string]any{"owner": owner, "clientId": "Iv23.x", "signer": map[string]any{"transit": map[string]any{"key": "github-app-e2e_" + strings.ToLower(owner)}}}
		if id != "" {
			spec["installationId"] = id
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": name}, "spec": spec}}
	}
	for name, c := range map[string]struct {
		u  *unstructured.Unstructured
		ok bool
	}{
		"named after its owner":       {inst("org-b", "org-b", "43"), true},
		"its owner as GitHub spells":  {inst("org-b", "Org-B", "43"), true},
		"not installed yet":           {inst("org-b", "org-b", ""), true},
		"named after another":         {inst("org-c", "org-b", "43"), false},
		"not a login":                 {inst("org_b", "org_b", "43"), false},
		"an installation not numeric": {inst("org-b", "org-b", "x43"), false},
	} {
		if _, err := installs.Create(ctx, c.u, dry); (err == nil) != c.ok {
			t.Errorf("%s: accepted=%v, want %v (%v)", name, err == nil, c.ok, err)
		}
	}
	// An approval (plans/organization-requests.md): an onboarder and no App; then the App and its key, together.
	const someone, other = "0e2c1a52-6a0b-5c55-8f0e-3d9f1f0b7a11", "1e2c1a52-6a0b-5c55-8f0e-3d9f1f0b7a11"
	approval := func(change func(spec map[string]any)) *unstructured.Unstructured {
		u := inst("org-d", "org-d", "")
		spec := u.Object["spec"].(map[string]any)
		delete(spec, "clientId")
		delete(spec, "signer")
		spec["onboarder"] = someone
		change(spec)
		return u
	}
	signer := map[string]any{"transit": map[string]any{"key": "github-app-e2e_org-d"}}
	for name, c := range map[string]struct {
		change func(map[string]any)
		ok     bool
	}{
		"an onboarder, no App":      {func(map[string]any) {}, true},
		"neither":                   {func(s map[string]any) { delete(s, "onboarder") }, false},
		"an onboarder not a user":   {func(s map[string]any) { s["onboarder"] = "alice" }, false},
		"an App without its key":    {func(s map[string]any) { s["clientId"] = "Iv23.x" }, false},
		"a key without its App":     {func(s map[string]any) { s["signer"] = signer }, false},
		"installed without its App": {func(s map[string]any) { s["installationId"] = "43" }, false},
	} {
		if _, err := installs.Create(ctx, approval(c.change), dry); (err == nil) != c.ok {
			t.Errorf("%s: accepted=%v, want %v (%v)", name, err == nil, c.ok, err)
		}
	}
	approved, err := installs.Create(ctx, approval(func(map[string]any) {}), metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func(map[string]any)
		ok     bool
	}{
		"its App made":         {func(s map[string]any) { s["clientId"], s["signer"] = "Iv23.x", signer }, true},
		"another's onboarding": {func(s map[string]any) { s["onboarder"] = other }, false},
		"no one's, its App made": {func(s map[string]any) {
			delete(s, "onboarder")
			s["clientId"], s["signer"] = "Iv23.x", signer
		}, false},
	} {
		u := approved.DeepCopy()
		c.change(u.Object["spec"].(map[string]any))
		if _, err := installs.Update(ctx, u, metav1.UpdateOptions{DryRun: dry.DryRun}); (err == nil) != c.ok {
			t.Errorf("%s: accepted=%v, want %v (%v)", name, err == nil, c.ok, err)
		}
	}
	created, err := installs.Create(ctx, inst("org-b", "Org-B", "43"), metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	changed := created.DeepCopy()
	_ = unstructured.SetNestedField(changed.Object, "org-b", "spec", "owner")
	if _, err := installs.Update(ctx, changed, metav1.UpdateOptions{}); err == nil {
		t.Error("its owner changed")
	}
	c := &InstallationChecker{Dyn: dyn, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now,
		Policy: func() *Policy { return nil }}
	c.Sync(ctx, created)
	got, err := installs.Get(ctx, "org-b", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if cond := acceptedCondition(got); cond["status"] != "False" || cond["reason"] != InstallationNoCatalog {
		t.Errorf("status %v (was the status write rejected?)", cond)
	}
	store := NewInstallationStore()
	if store.Upsert(got) || len(store.Accepted()) != 0 {
		t.Errorf("a refused installation is accepted: %v", store.Accepted())
	}
}

// GoogleCloudProject: a DNS label for a name, IDs of their shapes, global by default; a GitHubInstallation's link names
// one; angband-authz's status write passes the schema (plans/antigravity-harness.md, step 18d1).
func TestCRDGoogleCloudProjects(t *testing.T) {
	root := repoRoot(t)
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		filepath.Join(root, "deploy", "crds", "angband.io_googlecloudprojects.yaml"),
		filepath.Join(root, "deploy", "crds", "angband.io_githubinstallations.yaml")}}, ErrorIfCRDPathMissing: true}
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the CRD tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dry := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
	projects := dyn.Resource(v1alpha1.GoogleCloudProjectResource)
	project := func(name string, spec map[string]any) *unstructured.Unstructured {
		s := map[string]any{"projectId": "acme-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": "cluster"}
		for k, v := range spec {
			s[k] = v
			if v == nil {
				delete(s, k)
			}
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": name}, "spec": s}}
	}
	for name, c := range map[string]struct {
		u  *unstructured.Unstructured
		ok bool
	}{
		"its IDs":                       {project("acme", nil), true},
		"a location":                    {project("acme", map[string]any{"location": "europe-west1"}), true},
		"a name that isn't a label":     {project("acme.corp", nil), false},
		"no number":                     {project("acme", map[string]any{"projectNumber": nil}), false},
		"the ID for a number":           {project("acme", map[string]any{"projectNumber": "acme-gemini"}), false},
		"a pool that leaves its place":  {project("acme", map[string]any{"pool": "a/../../b"}), false},
		"a provider with a path":        {project("acme", map[string]any{"provider": "cluster/x"}), false},
		"a project ID with a path":      {project("acme", map[string]any{"projectId": "acme/gemini"}), false},
		"a location that is a hostname": {project("acme", map[string]any{"location": "evil.example"}), false},
	} {
		if _, err := projects.Create(ctx, c.u, dry); (err == nil) != c.ok {
			t.Errorf("%s: accepted=%v, want %v (%v)", name, err == nil, c.ok, err)
		}
	}
	installs := dyn.Resource(v1alpha1.GitHubInstallationResource)
	for link, ok := range map[string]bool{"acme": true, "acme-2": true, "Acme": false, "acme_2": false} {
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": "org-b"}, "spec": map[string]any{"owner": "org-b", "clientId": "Iv23.x", "google": link,
				"signer": map[string]any{"transit": map[string]any{"key": "github-app-e2e_org-b"}}}}}
		if _, err := installs.Create(ctx, u, dry); (err == nil) != ok {
			t.Errorf("link %q: accepted=%v, want %v (%v)", link, err == nil, ok, err)
		}
	}
	created, err := projects.Create(ctx, project("acme", nil), metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if l, _, _ := unstructured.NestedString(created.Object, "spec", "location"); l != "global" {
		t.Errorf("location %q, want global by default", l)
	}
	c := &GoogleProjectChecker{Dyn: dyn, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Client: http.DefaultClient,
		Mint: func(context.Context, string) (string, error) { return "", errors.New("no token here") }}
	c.Sync(ctx, created)
	got, err := projects.Get(ctx, "acme", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if cond := acceptedCondition(got); cond["status"] != "False" || cond["reason"] != GoogleProjectUnreachable {
		t.Errorf("status %v (was the status write rejected?)", cond)
	}
}

// AnthropicOrganization: a DNS label for a name (installations name it), IDs of their shapes; a GitHubInstallation's
// link names one; angband-authz's status write passes the schema (step 16a).
func TestCRDAnthropicOrganizations(t *testing.T) {
	root := repoRoot(t)
	env := &envtest.Environment{CRDInstallOptions: envtest.CRDInstallOptions{Paths: []string{
		filepath.Join(root, "deploy", "crds", "angband.io_anthropicorganizations.yaml"),
		filepath.Join(root, "deploy", "crds", "angband.io_githubinstallations.yaml")}}, ErrorIfCRDPathMissing: true}
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the CRD tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dry := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
	orgs := dyn.Resource(v1alpha1.AnthropicOrganizationResource)
	org := func(name string, spec map[string]any) *unstructured.Unstructured {
		s := map[string]any{"organizationId": "3f2a9c1e-0b4d-4e8f-9a7c-1d2e3f4a5b6c", "federationRuleId": "fdrl_01ABCDEFGH"}
		for k, v := range spec {
			s[k] = v
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AnthropicOrganization",
			"metadata": map[string]any{"name": name}, "spec": s}}
	}
	for name, c := range map[string]struct {
		u  *unstructured.Unstructured
		ok bool
	}{
		"its IDs":                     {org("acme", nil), true},
		"with a workspace":            {org("acme", map[string]any{"workspaceId": "wrkspc_01ABCDEFGH"}), true},
		"with a service account":      {org("acme", map[string]any{"serviceAccountId": "svac_01ABCDEFGH"}), true},
		"a name that isn't a label":   {org("acme.corp", nil), false},
		"not a federation rule":       {org("acme", map[string]any{"federationRuleId": "rule-1"}), false},
		"a placeholder for a rule":    {org("acme", map[string]any{"federationRuleId": "fdrl_..."}), false},
		"not a workspace":             {org("acme", map[string]any{"workspaceId": "ws-1"}), false},
		"an organization with spaces": {org("acme", map[string]any{"organizationId": "a b"}), false},
	} {
		if _, err := orgs.Create(ctx, c.u, dry); (err == nil) != c.ok {
			t.Errorf("%s: accepted=%v, want %v (%v)", name, err == nil, c.ok, err)
		}
	}
	installs := dyn.Resource(v1alpha1.GitHubInstallationResource)
	for link, ok := range map[string]bool{"acme": true, "acme-2": true, "Acme": false, "acme_2": false, "": true} {
		spec := map[string]any{"owner": "org-b", "clientId": "Iv23.x", "signer": map[string]any{"transit": map[string]any{"key": "github-app-e2e_org-b"}}}
		if link != "" {
			spec["anthropic"] = link
		}
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": "org-b"}, "spec": spec}}
		if _, err := installs.Create(ctx, u, dry); (err == nil) != ok {
			t.Errorf("link %q: accepted=%v, want %v (%v)", link, err == nil, ok, err)
		}
	}
	created, err := orgs.Create(ctx, org("acme", nil), metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := &AnthropicOrgChecker{Dyn: dyn, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now,
		Policy: func() *Policy { return nil }}
	c.Sync(ctx, created)
	got, err := orgs.Get(ctx, "acme", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if cond := acceptedCondition(got); cond["status"] != "False" || cond["reason"] != AnthropicOrgNoCatalog {
		t.Errorf("status %v (was the status write rejected?)", cond)
	}
}
