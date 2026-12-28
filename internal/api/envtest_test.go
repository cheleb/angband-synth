package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// The API against a real API server, with RBAC (envtest): every call is made as the user, so Kubernetes, not the
// API, decides what they reach. Both are angband:user:<id> there, the name their bindings have (angband-users').

const (
	aliceID = "a11ce000-0000-4000-8000-000000000001"
	bobID   = "b0b00000-0000-4000-8000-000000000002"
)

// agentsConfig is a user namespace's angband-agents configuration, as the chart renders it (format 4).
const agentsConfig = `
version: 5
credentials:
  anthropic:
    default: federated
    choices:
      federated: {secret: ANTHROPIC_FEDERATED, env: {ANTHROPIC_AUTH_TOKEN: ANGBAND_PH_ANTHROPIC_FEDERATED}, hosts: [api.anthropic.com], byGrant: true}
      personal: {secret: CLAUDE_OAUTH, env: {CLAUDE_CODE_OAUTH_TOKEN: ANGBAND_PH_CLAUDE_OAUTH}, hosts: [api.anthropic.com]}
image: example.org/agent:1
imagePullPolicy: IfNotPresent
caBundle: angband-ca
gateway: {namespace: angband-egress, name: angband-egress}
hosts: [github.com, api.github.com, api.anthropic.com]
authz: {namespace: angband-egress, labels: {app: angband-authz}}
forge: https://github.com
git: {name: angband-agent, email: angband-agent@users.noreply.github.com}
workspace: {size: 1Gi}
`

func startKube(t *testing.T) *rest.Config {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the envtest tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	_, file, _, _ := runtime.Caller(0)
	env := &envtest.Environment{
		CRDInstallOptions:     envtest.CRDInstallOptions{Paths: []string{filepath.Join(filepath.Dir(file), "..", "..", "deploy", "crds")}},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	return cfg
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// seed makes what the chart and the CLI would have made: the users' namespaces, their configuration, their Roles
// (a reader's rights, bound to each user only), an agent of Alice's and a triggered run of Bob's.
func seed(t *testing.T, ctx context.Context, kc kubernetes.Interface, dyn dynamic.Interface) {
	alice, bob := agent.UserNamespace(aliceID), agent.UserNamespace(bobID)
	// The profiles (format version 5): the configuration's, which everyone reads.
	must[*unstructured.Unstructured](t)(dyn.Resource(v1alpha1.ProfileResource).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "Profile", "metadata": map[string]any{"name": "repo-rw"},
		"spec": map[string]any{"secrets": []any{"GITHUB_APP_RW"}, "hosts": []any{"github.com", "api.github.com"}, "repoScoped": []any{"GITHUB_APP_RW"},
			"env": []any{map[string]any{"name": "GH_TOKEN", "placeholder": "ANGBAND_PH_GITHUB_APP_RW"}}, "triggers": true},
	}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "profiles"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"angband.io"}, Resources: []string{"profiles"}, Verbs: []string{"get", "list", "watch"}}}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "profiles"},
		Subjects: []rbacv1.Subject{{Kind: "Group", Name: "system:authenticated", APIGroup: rbacv1.GroupName}},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "profiles"}}, metav1.CreateOptions{}))
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "angband-reader"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"configmaps", "pods", "persistentvolumeclaims"}, Verbs: []string{"get", "list"}},
			{APIGroups: []string{"apps"}, Resources: []string{"statefulsets"}, Verbs: []string{"get", "list"}},
			{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"get", "list"}},
			{APIGroups: []string{"angband.io"}, Resources: []string{"agentgrants", "agentgrants/status"}, Verbs: []string{"get", "list"}},
		},
	}, metav1.CreateOptions{}))
	for ns, subject := range map[string]rbacv1.Subject{
		alice: {Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName},
		bob:   {Kind: "User", Name: "angband:user:" + bobID, APIGroup: rbacv1.GroupName},
	} {
		must[*corev1.Namespace](t)(kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}))
		must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps(ns).Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: agent.ConfigMapName}, Data: map[string]string{agent.ConfigKey: agentsConfig}}, metav1.CreateOptions{}))
		must[*rbacv1.RoleBinding](t)(kc.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "user"}, Subjects: []rbacv1.Subject{subject},
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "angband-reader"}}, metav1.CreateOptions{}))
	}
	must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps(alice).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: agent.UserConfigMapName}, Data: map[string]string{"anthropic": "personal"}}, metav1.CreateOptions{}))

	labels := map[string]string{"app": "angband-agent", agent.LabelAgent: "orca"}
	must[*appsv1.StatefulSet](t)(kc.AppsV1().StatefulSets(alice).Create(ctx, &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: agent.StatefulSetName("orca"), Labels: labels,
			Annotations: map[string]string{agent.AnnotationRepo: "cheleb/angband-orca"}},
		Spec: appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: agent.Container, Image: "example.org/agent:1"}}}}},
	}, metav1.CreateOptions{}))
	must[*unstructured.Unstructured](t)(dyn.Resource(agent.GrantGVR).Namespace(alice).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant", "metadata": map[string]any{"name": "orca"},
		"spec": map[string]any{"secrets": []any{"GITHUB_APP_RW"}, "hosts": []any{"api.github.com"}, "expiresAt": "2030-01-01T00:00:00Z"},
	}}, metav1.CreateOptions{}))

	must[*batchv1.Job](t)(kc.BatchV1().Jobs(bob).Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "angband-x1y2z",
			Labels:      map[string]string{agent.LabelRun: "true", agent.LabelAgent: "angband-x1y2z", "angband.io/issue": "42"},
			Annotations: map[string]string{agent.AnnotationRepo: "cheleb/angband-synth", "angband.io/trigger": "angband:orca"}},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{Name: agent.Container, Image: "example.org/agent:1"}}}}},
	}, metav1.CreateOptions{}))
}

func TestAsTheUser(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)

	gh := newFakeGitHub(t)
	s, hs := testServer(t, gh, admin)
	s.Own = kc
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	get := func(path, tok string, out any) int {
		t.Helper()
		st, _, b := do(t, hs, call{method: "GET", path: path, token: tok})
		if out != nil && st == 200 {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatalf("%s: %v: %s", path, err, b)
			}
		}
		return st
	}

	t.Run("each user sees their own agents only", func(t *testing.T) {
		var l gen.AgentList
		if st := get("/v1/agents", alice, &l); st != 200 || len(l.Agents) != 1 {
			t.Fatalf("alice: %d %+v", st, l)
		}
		a := l.Agents[0]
		if a.Name != "orca" || a.Repository != "cheleb/angband-orca" || a.State != gen.AgentStateMissing ||
			a.Grant.State != gen.GrantStatePending || a.Grant.Secrets == nil || (*a.Grant.Secrets)[0] != "GITHUB_APP_RW" ||
			a.Grant.ExpiresAt == nil || a.Workspace.State != gen.AgentWorkspaceStateMissing {
			t.Errorf("alice's agent: %+v", a)
		}
		if st := get("/v1/agents", bob, &l); st != 200 || len(l.Agents) != 0 {
			t.Errorf("bob sees agents: %d %+v", st, l)
		}
		var one gen.Agent
		if st := get("/v1/agents/orca", alice, &one); st != 200 || one.Name != "orca" {
			t.Errorf("alice's orca: %d", st)
		}
		for _, p := range []string{"/v1/agents/orca", "/v1/agents/orca/decisions"} {
			if st := get(p, bob, nil); st != 404 {
				t.Errorf("bob, %s: %d, want 404", p, st)
			}
		}
	})

	t.Run("each user sees their own runs only", func(t *testing.T) {
		var l gen.RunList
		if st := get("/v1/runs", bob, &l); st != 200 || len(l.Runs) != 1 || l.Runs[0].Trigger == nil || l.Runs[0].Trigger.Issue != 42 ||
			l.Runs[0].State != gen.RunStatePending {
			t.Fatalf("bob's runs: %d %+v", get("/v1/runs", bob, nil), l)
		}
		if st := get("/v1/runs", alice, &l); st != 200 || len(l.Runs) != 0 {
			t.Errorf("alice sees runs: %+v", l)
		}
		if st := get("/v1/runs/angband-x1y2z", alice, nil); st != 404 {
			t.Errorf("alice, bob's run: %d, want 404", st)
		}
	})

	// Alice is an admin: she has the Role the chart binds to api.admins in the agents' namespace. Bob doesn't.
	t.Run("the organization's runs are an admin's to read", func(t *testing.T) {
		const shared, run = "angband-agents", "angband-scala-58c2k"
		s.AgentsNamespace = shared
		must[*corev1.Namespace](t)(kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: shared}}, metav1.CreateOptions{}))
		must[*rbacv1.Role](t)(kc.RbacV1().Roles(shared).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "admins"}, Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"list"}},
			{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"list"}},
			{APIGroups: []string{""}, Resources: []string{"pods/log"}, Verbs: []string{"get"}}}}, metav1.CreateOptions{}))
		must[*rbacv1.RoleBinding](t)(kc.RbacV1().RoleBindings(shared).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "admins"},
			Subjects: []rbacv1.Subject{{Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName}},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "admins"}}, metav1.CreateOptions{}))
		must[*batchv1.Job](t)(kc.BatchV1().Jobs(shared).Create(ctx, &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: run, Labels: map[string]string{agent.LabelRun: "true", agent.LabelAgent: run, "angband.io/issue": "16"},
				Annotations: map[string]string{agent.AnnotationRepo: "o/angband-scala", "angband.io/trigger": "angband:implement"}},
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever,
				Containers: []corev1.Container{{Name: agent.Container, Image: "example.org/agent:1"}}}}},
		}, metav1.CreateOptions{}))

		var l gen.RunList
		for deadline := time.Now().Add(10 * time.Second); get("/v1/runs?owner=organization", alice, &l) != 200 && time.Now().Before(deadline); {
			time.Sleep(100 * time.Millisecond) // RBAC takes a moment
		}
		if len(l.Runs) != 1 || l.Runs[0].Name != run || l.Runs[0].Trigger == nil || l.Runs[0].Trigger.Issue != 16 {
			t.Fatalf("the organization's runs, to an admin: %+v", l)
		}
		if st := get("/v1/runs/"+run+"?owner=organization", alice, nil); st != 200 {
			t.Errorf("one of them: %d", st)
		}
		var own gen.RunList
		if st := get("/v1/runs?owner=me", alice, &own); st != 200 || len(own.Runs) != 0 {
			t.Errorf("her own: %d %+v", st, own)
		}
		// Not hers: never there without asking for the organization's.
		for _, p := range []string{"/v1/runs/" + run, "/v1/runs/" + run + "/output"} {
			if st := get(p, alice, nil); st != 404 {
				t.Errorf("%s: %d, want 404", p, st)
			}
		}
		for _, p := range []string{"/v1/runs", "/v1/runs/" + run, "/v1/runs/" + run + "/output"} {
			st, h, b := do(t, hs, call{method: "GET", path: p + "?owner=organization", token: bob})
			problem(t, "bob, "+p, st, h, b, 403, gen.Forbidden)
		}
		st, h, b := do(t, hs, call{method: "GET", path: "/v1/runs?owner=alice", token: bob})
		problem(t, "an owner that isn't one", st, h, b, 400, gen.Invalid)
		// Reading is all: the parameter doesn't reach what stops a run.
		if st, _, _ := do(t, hs, call{method: "DELETE", path: "/v1/runs/" + run + "?owner=organization", token: alice}); st != 404 {
			t.Errorf("stopping it: %d, want 404", st)
		}
		s.AgentsNamespace = ""
		st, h, b = do(t, hs, call{method: "GET", path: "/v1/runs?owner=organization", token: alice})
		problem(t, "where nothing says their namespace", st, h, b, 501, gen.NotImplemented)
	})

	// Alice is an admin: the chart's angband-api-admins lets her write Profiles. Bob isn't.
	t.Run("profiles, declared by an admin", func(t *testing.T) {
		s.OwnDyn = dyn
		must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "profile-admins"},
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{"angband.io"}, Resources: []string{"profiles"}, Verbs: []string{"get", "create", "update", "delete"}}}}, metav1.CreateOptions{}))
		must[*rbacv1.ClusterRoleBinding](t)(kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "profile-admins"},
			Subjects: []rbacv1.Subject{{Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName}},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "profile-admins"}}, metav1.CreateOptions{}))
		put := func(name, body, tok string) (int, http.Header, []byte) {
			t.Helper()
			return do(t, hs, call{method: "PUT", path: "/v1/profiles/" + name, body: body, token: tok})
		}
		const mine = `{"secrets": ["GITHUB_APP_RO"], "hosts": ["github.com"], "env": [{"name": "GH_TOKEN", "placeholder": "ANGBAND_PH_GITHUB_APP_RO"}], "triggers": true}`
		var st int
		var b []byte
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) { // RBAC takes a moment
			if st, _, b = put("mine", mine, alice); st == 200 {
				break
			}
		}
		var p gen.Profile
		if st != 200 || json.Unmarshal(b, &p) != nil || p.DeclaredBy == nil || *p.DeclaredBy != "alice" || p.Triggers == nil || !*p.Triggers ||
			p.Image != "example.org/agent:1" || p.Env == nil || (*p.Env)[0].Name != "GH_TOKEN" {
			t.Fatalf("Alice declares one: %d %s", st, b)
		}
		// What she left to the cluster is filled in, and said to be: the answer, declared again, freezes nothing.
		defaults := func(what string, p gen.Profile, want ...gen.ProfileClusterDefaults) {
			t.Helper()
			if p.ClusterDefaults == nil || !slices.Equal(*p.ClusterDefaults, want) {
				t.Errorf("%s: the cluster's defaults are %v, want %v", what, p.ClusterDefaults, want)
			}
		}
		const harness, image, size = gen.ProfileClusterDefaultsHarness, gen.ProfileClusterDefaultsImage, gen.ProfileClusterDefaultsWorkspaceSize
		defaults("none set", p, harness, image, size)
		if p.Harness == nil || *p.Harness != "claude" || p.Credentials == nil || !slices.Equal(*p.Credentials, []string{"anthropic"}) {
			t.Errorf("its harness: %v, on %v", p.Harness, p.Credentials)
		}
		// Set to what the default is today is still set.
		for body, want := range map[string][]gen.ProfileClusterDefaults{
			`{"hosts": ["github.com"], "image": "example.org/agent:1"}`:                         {harness, size},
			`{"hosts": ["github.com"], "workspaceSize": "1Gi"}`:                                 {harness, image},
			`{"hosts": ["github.com"], "image": "example.org/agent:1", "workspaceSize": "1Gi"}`: {harness},
			`{"hosts": ["github.com"], "harness": "claude"}`:                                    {image, size},
		} {
			var set gen.Profile
			if st, _, b := put("sized", body, alice); st != 200 || json.Unmarshal(b, &set) != nil {
				t.Fatalf("%s: %d %s", body, st, b)
			}
			defaults(body, set, want...)
		}
		if st, _, b := do(t, hs, call{method: "DELETE", path: "/v1/profiles/sized", token: alice}); st != 204 {
			t.Fatalf("removing it: %d %s", st, b)
		}
		var pl gen.ProfileList
		if get("/v1/profiles", bob, &pl); len(pl.Profiles) != 2 || pl.Profiles[0].Name != "mine" || pl.Profiles[1].DeclaredBy != nil {
			t.Errorf("Bob sees it, and the configuration's as such: %+v", pl)
		} else {
			defaults("in the list", pl.Profiles[0], harness, image, size)
			defaults("the configuration's", pl.Profiles[1], harness, image, size)
		}
		var pv gen.Providers
		if st := get("/v1/providers", bob, &pv); st != 200 || !slices.Equal(pv.Hosts, []string{"api.anthropic.com", "api.github.com", "github.com"}) || pv.Secrets != nil {
			t.Errorf("the providers: %d %+v", st, pv)
		}
		if h := pv.Harnesses; h == nil || len(*h) != 1 || (*h)[0].Name != "claude" || !*(*h)[0].Default || !slices.Equal((*h)[0].Credentials, []string{"anthropic"}) {
			t.Errorf("the harnesses: %+v", h)
		}

		st, h, b := put("bobs", mine, bob)
		problem(t, "Bob declares one", st, h, b, 403, gen.Forbidden)
		st, h, b = do(t, hs, call{method: "DELETE", path: "/v1/profiles/mine", token: bob})
		problem(t, "Bob removes Alice's", st, h, b, 403, gen.Forbidden)
		for what, c := range map[string]struct{ name, body, word string }{
			"a host no provider has":          {"mine", `{"hosts": ["github.com", "exfiltrate.example.com"]}`, "exfiltrate.example.com is no provider's"},
			"a person's secret, for triggers": {"mine", `{"secrets": ["CLAUDE_OAUTH"], "hosts": ["api.anthropic.com"], "triggers": true}`, "a person's secret"},
			"a harness the cluster hasn't":    {"mine", `{"hosts": ["github.com"], "harness": "nobodys"}`, "no harness"},
			"a value in env":                  {"mine", `{"hosts": ["github.com"], "env": [{"name": "X", "placeholder": "ghp_value"}]}`, ""},
		} {
			st, h, b := put(c.name, c.body, alice)
			problem(t, what, st, h, b, 400, gen.Invalid)
			if !strings.Contains(string(b), c.word) {
				t.Errorf("%s: %s, want %q", what, b, c.word)
			}
		}
		st, h, b = put("repo-rw", mine, alice)
		problem(t, "the configuration's, replaced", st, h, b, 409, gen.Conflict)
		st, h, b = do(t, hs, call{method: "DELETE", path: "/v1/profiles/repo-rw", token: alice})
		problem(t, "the configuration's, removed", st, h, b, 409, gen.Conflict)

		// One a repository's trigger names stays usable by triggers, and stays.
		must[*unstructured.Unstructured](t)(dyn.Resource(v1alpha1.RepositoryResource).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "Repository", "metadata": map[string]any{"name": "o.r"},
			"spec": map[string]any{"repository": "o/r", "profile": "mine", "triggers": []any{map[string]any{"label": "go", "command": []any{"true"}}}},
		}}, metav1.CreateOptions{}))
		st, h, b = do(t, hs, call{method: "DELETE", path: "/v1/profiles/mine", token: alice})
		problem(t, "removing one a trigger uses", st, h, b, 409, gen.Conflict)
		if !strings.Contains(string(b), "o/r") {
			t.Errorf("which repository: %s", b)
		}
		st, h, b = put("mine", `{"secrets": ["GITHUB_APP_RO"], "hosts": ["github.com"]}`, alice)
		problem(t, "no longer usable by triggers", st, h, b, 409, gen.Conflict)
		if err := dyn.Resource(v1alpha1.RepositoryResource).Delete(ctx, "o.r", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if st, _, b := do(t, hs, call{method: "DELETE", path: "/v1/profiles/mine", token: alice}); st != 204 {
			t.Errorf("Alice removes hers: %d %s", st, b)
		}
		if st, _, _ := do(t, hs, call{method: "DELETE", path: "/v1/profiles/mine", token: alice}); st != 404 {
			t.Errorf("twice: %d", st)
		}
	})

	t.Run("me, profiles and credentials", func(t *testing.T) {
		var me gen.Me
		if st := get("/v1/me", alice, &me); st != 200 || me.Github != "alice" || me.Preferences.Credentials["anthropic"] != "personal" {
			t.Errorf("alice: %d %+v", st, me)
		}
		var bobMe gen.Me // a fresh value: decoding into alice's would merge her preferences in
		if st := get("/v1/me", bob, &bobMe); st != 200 || bobMe.Github != "bob" || len(bobMe.Preferences.Credentials) != 0 {
			t.Errorf("bob: %d %+v", st, bobMe)
		}
		var pl gen.ProfileList
		if st := get("/v1/profiles", alice, &pl); st != 200 || pl.Default != "repo-rw" || len(pl.Profiles) != 1 ||
			pl.Profiles[0].Image != "example.org/agent:1" || pl.Profiles[0].WorkspaceSize != "1Gi" {
			t.Errorf("profiles: %d %+v", st, pl)
		}
		var cl gen.CredentialProviderList
		if st := get("/v1/credentials", bob, &cl); st != 200 || len(cl.Providers) != 1 || len(cl.Providers[0].Choices) != 2 {
			t.Fatalf("credentials: %d %+v", st, cl)
		}
		for _, c := range cl.Providers[0].Choices {
			if want := c.Name == "personal"; c.Personal == nil || *c.Personal != want {
				t.Errorf("credential %s: personal %v", c.Name, c.Personal)
			}
		}
	})

	// The proof that the API acts as the user: take Alice's RoleBinding away, and the same token reaches nothing.
	// The API's own identity (here, an admin) could read everything.
	t.Run("Kubernetes decides", func(t *testing.T) {
		ns := agent.UserNamespace(aliceID)
		rb := must[*rbacv1.RoleBinding](t)(kc.RbacV1().RoleBindings(ns).Get(ctx, "user", metav1.GetOptions{}))
		if err := kc.RbacV1().RoleBindings(ns).Delete(ctx, "user", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		st, h, b := do(t, hs, call{method: "GET", path: "/v1/agents", token: alice})
		problem(t, "alice without her RoleBinding", st, h, b, 403, gen.Forbidden)
		rb.ResourceVersion = ""
		must[*rbacv1.RoleBinding](t)(kc.RbacV1().RoleBindings(ns).Create(ctx, rb, metav1.CreateOptions{}))
		deadline := time.Now().Add(10 * time.Second)
		for get("/v1/agents", alice, nil) != 200 {
			if time.Now().After(deadline) {
				t.Fatal("alice's rights didn't come back with her RoleBinding")
			}
			time.Sleep(100 * time.Millisecond)
		}
	})

	t.Run("logging in", func(t *testing.T) {
		st, _, b := do(t, hs, call{method: "POST", path: "/v1/login/device/token", body: `{"loginId":"` + dcAlice + `"}`})
		var tok gen.Token
		if err := json.Unmarshal(b, &tok); err != nil || st != 200 || tok.User.Github != "alice" || tok.User.Id.String() != aliceID ||
			tok.User.Preferences.Credentials["anthropic"] != "personal" {
			t.Fatalf("login: %d %s", st, b)
		}
		var me gen.Me
		if st := get("/v1/me", tok.Token, &me); st != 200 || me.Id.String() != aliceID {
			t.Errorf("the new token: %d", st)
		}
	})

	// The actions Kubernetes completes without controllers (envtest has none: no pod, no garbage collection, no
	// angband-authz). Starting, deleting, checking and exec are the e2e's (T120).
	t.Run("actions", func(t *testing.T) {
		grantWriter(t, ctx, kc)
		send := func(method, path, body, tok string, out any) (int, http.Header, []byte) {
			t.Helper()
			st, h, b := do(t, hs, call{method: method, path: path, body: body, token: tok})
			if out != nil && st/100 == 2 {
				if err := json.Unmarshal(b, out); err != nil {
					t.Fatalf("%s: %v: %s", path, err, b)
				}
			}
			return st, h, b
		}

		var ex gen.Expiry
		before := time.Now()
		if st, _, b := send("POST", "/v1/agents/orca/extend", `{"ttlSeconds":7200}`, alice, &ex); st != 200 ||
			ex.ExpiresAt.Before(before.Add(2*time.Hour-time.Second)) || ex.ExpiresAt.After(time.Now().Add(2*time.Hour)) {
			t.Errorf("extend: %d %s", st, b)
		}
		var a gen.Agent
		if get("/v1/agents/orca", alice, &a); a.Grant.ExpiresAt == nil || !a.Grant.ExpiresAt.Equal(ex.ExpiresAt) {
			t.Errorf("the grant's expiry: %v, want %v", a.Grant.ExpiresAt, ex.ExpiresAt)
		}
		st, h, b := send("POST", "/v1/agents/orca/extend", `{"ttlSeconds":7200}`, bob, nil)
		problem(t, "bob extends alice's agent", st, h, b, 404, gen.NotFound)

		// up: what's refused before anything is made.
		st, h, b = send("PUT", "/v1/agents/orca", `{"repository":"cheleb/another"}`, alice, nil)
		problem(t, "a name taken by another repository", st, h, b, 409, gen.NameTaken)
		st, h, b = send("PUT", "/v1/agents/kraken", `{"repository":"cheleb/kraken","profile":"root"}`, alice, nil)
		problem(t, "no such profile", st, h, b, 400, gen.Invalid)
		st, h, b = send("PUT", "/v1/agents/kraken", `{"repository":"cheleb/kraken","credentials":{"anthropic":"stolen"}}`, alice, nil)
		problem(t, "no such credential", st, h, b, 400, gen.Invalid)
		// The same refusal as a stream: an error event, after a 200.
		req := must[*http.Request](t)(http.NewRequest("PUT", hs.URL+"/v1/agents/orca", strings.NewReader(`{"repository":"cheleb/another"}`)))
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		res := must[*http.Response](t)(http.DefaultClient.Do(req))
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" ||
			!strings.Contains(string(body), "event: error\ndata: {") || !strings.Contains(string(body), `"code":"name_taken"`) {
			t.Errorf("up as a stream: %d %s", res.StatusCode, body)
		}
		if l, _ := kc.AppsV1().StatefulSets(agent.UserNamespace(aliceID)).List(ctx, metav1.ListOptions{}); len(l.Items) != 1 {
			t.Errorf("a refused start made something: %d StatefulSets", len(l.Items))
		}

		// Preferences: replaced, checked against the cluster's choices; each user's own.
		var p gen.Preferences
		if st, _, b := send("PUT", "/v1/me/preferences", `{"credentials":{"anthropic":"federated"}}`, alice, &p); st != 200 || p.Credentials["anthropic"] != "federated" {
			t.Errorf("alice's preferences: %d %s", st, b)
		}
		var me gen.Me
		if get("/v1/me", alice, &me); me.Preferences.Credentials["anthropic"] != "federated" {
			t.Errorf("alice's preferences, read back: %+v", me.Preferences)
		}
		st, h, b = send("PUT", "/v1/me/preferences", `{"credentials":{"anthropic":"stolen"}}`, alice, nil)
		problem(t, "a choice the cluster doesn't offer", st, h, b, 400, gen.Invalid)
		if st, _, b := send("PUT", "/v1/me/preferences", `{"credentials":{"anthropic":"personal"}}`, bob, &p); st != 200 {
			t.Errorf("bob's preferences (a new ConfigMap): %d %s", st, b)
		}
		var none gen.Preferences // a fresh value: decoding into p would merge
		if st, _, b := send("PUT", "/v1/me/preferences", `{"credentials":{}}`, alice, &none); st != 200 || len(none.Credentials) != 0 {
			t.Errorf("alice back to the defaults: %d %s", st, b)
		}
		cm := must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps(agent.UserNamespace(bobID)).Get(ctx, agent.UserConfigMapName, metav1.GetOptions{}))
		if cm.Data["anthropic"] != "personal" {
			t.Errorf("bob's ConfigMap: %v", cm.Data)
		}

		// A run: stopped by its owner only (bob's has no grant: envtest collects no garbage).
		st, h, b = send("DELETE", "/v1/runs/angband-x1y2z", "", alice, nil)
		problem(t, "alice stops bob's run", st, h, b, 404, gen.NotFound)
		st, h, b = send("GET", "/v1/runs/angband-x1y2z/output", "", alice, nil)
		problem(t, "alice reads bob's run", st, h, b, 404, gen.NotFound)
		if st, _, b := send("DELETE", "/v1/runs/angband-x1y2z", "", bob, nil); st != 204 {
			t.Errorf("bob stops his run: %d %s", st, b)
		}
		if get("/v1/runs/angband-x1y2z", bob, nil) != 404 {
			t.Error("bob's run is still there")
		}
	})

	t.Run("a user suspended or deleted is refused at once", func(t *testing.T) {
		s.Users.Remove(aliceID)
		st, h, b := do(t, hs, call{method: "GET", path: "/v1/agents", token: alice})
		problem(t, "alice, no longer active", st, h, b, 401, gen.Unauthenticated)
		if get("/v1/agents", bob, nil) != 200 {
			t.Error("bob refused too")
		}
	})
}

// grantWriter gives both users what the chart's angband-user Role gives them to act (and the gateway's Service to
// read, for up): bound only now, so that the tests before see a reader's rights.
func grantWriter(t *testing.T, ctx context.Context, kc kubernetes.Interface) {
	must[*rbacv1.ClusterRole](t)(kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "angband-writer"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"angband.io"}, Resources: []string{"agentgrants"}, Verbs: []string{"create", "update", "patch", "delete"}},
			{APIGroups: []string{"apps"}, Resources: []string{"statefulsets"}, Verbs: []string{"create", "update", "patch", "delete"}},
			{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"delete"}},
			{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"create"}},
			{APIGroups: []string{""}, Resources: []string{"configmaps"}, ResourceNames: []string{agent.UserConfigMapName}, Verbs: []string{"update"}},
		},
	}, metav1.CreateOptions{}))
	must[*corev1.Namespace](t)(kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "angband-egress"}}, metav1.CreateOptions{}))
	must[*corev1.Service](t)(kc.CoreV1().Services("angband-egress").Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "angband-egress"},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 443}}}}, metav1.CreateOptions{}))
	must[*rbacv1.Role](t)(kc.RbacV1().Roles("angband-egress").Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "gateway"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"services"}, ResourceNames: []string{"angband-egress"}, Verbs: []string{"get"}}},
	}, metav1.CreateOptions{}))
	users := []rbacv1.Subject{{Kind: "User", Name: "angband:user:" + aliceID, APIGroup: rbacv1.GroupName}, {Kind: "User", Name: "angband:user:" + bobID, APIGroup: rbacv1.GroupName}}
	must[*rbacv1.RoleBinding](t)(kc.RbacV1().RoleBindings("angband-egress").Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "gateway"},
		Subjects: users, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "gateway"}}, metav1.CreateOptions{}))
	for i, ns := range []string{agent.UserNamespace(aliceID), agent.UserNamespace(bobID)} {
		must[*rbacv1.RoleBinding](t)(kc.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writer"},
			Subjects: users[i : i+1], RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "angband-writer"}}, metav1.CreateOptions{}))
	}
}
