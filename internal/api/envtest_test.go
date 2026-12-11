package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// The API against a real API server, with RBAC (envtest): every call is made as the user, so Kubernetes, not the
// API, decides what they reach. Alice is known to Kubernetes by name, Bob by group (the two forms of users[].kube).

const (
	aliceID = "a11ce000-0000-4000-8000-000000000001"
	bobID   = "b0b00000-0000-4000-8000-000000000002"
)

// agentsConfig is a user namespace's angband-agents configuration, as the chart renders it (format 4).
const agentsConfig = `
version: 4
credentials:
  anthropic:
    default: federated
    choices:
      federated: {secret: ANTHROPIC_FEDERATED, env: {ANTHROPIC_AUTH_TOKEN: ANGBAND_PH_ANTHROPIC_FEDERATED}, hosts: [api.anthropic.com]}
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
profiles:
  repo-rw:
    secrets: [GITHUB_APP_RW]
    hosts: [github.com, api.github.com]
    repoScoped: [GITHUB_APP_RW]
    env: {GH_TOKEN: ANGBAND_PH_GITHUB_APP_RW}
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
		alice: {Kind: "User", Name: "alice@example.com", APIGroup: rbacv1.GroupName},
		bob:   {Kind: "Group", Name: "team-bob", APIGroup: rbacv1.GroupName},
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

	t.Run("a user removed is refused at once", func(t *testing.T) {
		c := *s.Config.Get()
		c.Users = c.Users[1:] // without alice
		s.Config.cur.Store(&c)
		st, h, b := do(t, hs, call{method: "GET", path: "/v1/agents", token: alice})
		problem(t, "alice, removed", st, h, b, 401, gen.Unauthenticated)
		if get("/v1/agents", bob, nil) != 200 {
			t.Error("bob refused too")
		}
	})
}
