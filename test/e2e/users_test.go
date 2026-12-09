//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/logsvc"
)

// Users (plans/phase-7g-users.md, step 2): the two users of deploy/values/e2e.yaml, each with a namespace of their own.
const (
	aliceID = "a11ce000-0000-4000-8000-000000000001"
	bobID   = "b0b00000-0000-4000-8000-000000000002"
)

// chartUser is a user of the chart's list: their ServiceAccount (the kube subject the values name), with no binding
// of the test's own, and a kubeconfig whose context names their namespace, as theirs would.
func chartUser(t *testing.T, name, id string) (user, *kubernetes.Clientset) {
	t.Helper()
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: E.ns}}
	if _, err := E.kc.CoreV1().ServiceAccounts(E.ns).Create(bg(t), sa, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = E.kc.CoreV1().ServiceAccounts(E.ns).Delete(bg(t), name, metav1.DeleteOptions{}) })
	u := user{name: name, kubeconfig: kubeconfigFor(t, t, name, "angband-u-"+id)}
	cfg, err := clientcmd.BuildConfigFromFlags("", u.kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	kc, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return u, kc
}

func TestUsers(t *testing.T) {
	alice, aliceKC := chartUser(t, "e2e-alice", aliceID)
	bob, bobKC := chartUser(t, "e2e-bob", bobID)
	aliceNS := "angband-u-" + aliceID
	const name = "t116"
	t.Cleanup(func() { alice.run(t, "", "down", name, "--yes") })

	t.Run("T116a a user's agent runs in their namespace, through the gateway", func(t *testing.T) {
		start := time.Now()
		// up waits for angband-authz to accept the grant in Alice's namespace, and clones through the gateway with the
		// CA bundle trust-manager wrote there: each a part of the namespace being an agents' one.
		if r := alice.run(t, "", "up", E.repo, "--name", name, "--ttl", "20m"); r.code != 0 {
			t.Fatalf("up as Alice: %s", r)
		}
		if _, err := E.kc.AppsV1().StatefulSets(aliceNS).Get(bg(t), "agent-"+name, metav1.GetOptions{}); err != nil {
			t.Fatalf("the agent isn't in Alice's namespace: %v", err)
		}
		if _, ok := E.waitLogFor(t, start, 30*time.Second, func(l LogLine) bool {
			return l.Str("msg") == "allow" && l.Str("agent") == name && l.Str("pod") == "agent-"+name+"-0"
		}); !ok {
			t.Error("no allow for Alice's agent in angband-authz's log")
		}
		if r := alice.run(t, "", "exec", name, "--", "echo", "alice-was-here"); r.code != 0 || !strings.Contains(r.stdout, "alice-was-here") {
			t.Errorf("the control, Alice in her own agent: %s", r)
		}
	})

	t.Run("T116b another user can't drive or read it", func(t *testing.T) {
		if r := bob.run(t, "", "-n", aliceNS, "exec", name, "--", "echo", "bob-was-here"); r.code == 0 || strings.Contains(r.stdout, "bob-was-here") {
			t.Errorf("Bob ran a command in Alice's agent: %s", r)
		}
		if _, err := bobKC.CoreV1().Pods(aliceNS).List(bg(t), metav1.ListOptions{}); !apierrors.IsForbidden(err) {
			t.Errorf("Bob lists Alice's pods: %v", err)
		}
		if _, err := aliceKC.CoreV1().Pods(aliceNS).List(bg(t), metav1.ListOptions{}); err != nil {
			t.Errorf("the control, Alice lists her pods: %v", err)
		}
		// Nor in the shared namespace: users are bound in their own only.
		if _, err := aliceKC.CoreV1().Pods(E.ns).List(bg(t), metav1.ListOptions{}); !apierrors.IsForbidden(err) {
			t.Errorf("Alice lists the shared namespace's pods: %v", err)
		}
		if r := bob.run(t, "", "up", E.repo, "--name", name, "-n", aliceNS); r.code == 0 {
			t.Errorf("Bob started an agent in Alice's namespace: %s", r)
		}
	})

	t.Run("T116c a user's own preference picks the default credential; the flag overrides it", func(t *testing.T) {
		pref := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: agent.UserConfigMapName}, Data: map[string]string{"anthropic": "personal"}}
		if _, err := aliceKC.CoreV1().ConfigMaps(aliceNS).Create(bg(t), pref, metav1.CreateOptions{}); err != nil {
			t.Fatalf("Alice writes her own preference: %v", err)
		}
		t.Cleanup(func() {
			_ = E.kc.CoreV1().ConfigMaps(aliceNS).Delete(bg(t), agent.UserConfigMapName, metav1.DeleteOptions{})
		})
		// Bob can't change it, nor the chart's ConfigMap next to it.
		if _, err := bobKC.CoreV1().ConfigMaps(aliceNS).Get(bg(t), agent.UserConfigMapName, metav1.GetOptions{}); !apierrors.IsForbidden(err) {
			t.Errorf("Bob reads Alice's preference: %v", err)
		}
		cm, err := aliceKC.CoreV1().ConfigMaps(aliceNS).Get(bg(t), agent.ConfigMapName, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		cm.Data["config.yaml"] += "\n"
		if _, err := aliceKC.CoreV1().ConfigMaps(aliceNS).Update(bg(t), cm, metav1.UpdateOptions{}); !apierrors.IsForbidden(err) {
			t.Errorf("Alice changes the chart's angband-agents: %v", err)
		}
		// up re-applies the grant from the profile and the credentials: run it again, with and without the flag.
		secrets := func() string {
			g, err := E.dyn.Resource(agentGrantGVR).Namespace(aliceNS).Get(bg(t), name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			s, _ := g.Object["spec"].(map[string]any)["secrets"].([]any)
			var out []string
			for _, v := range s {
				out = append(out, v.(string))
			}
			return strings.Join(out, ",")
		}
		r := alice.run(t, "", "up", E.repo, "--name", name, "--ttl", "20m")
		if r.code != 0 || !strings.Contains(r.stdout, "anthropic=personal (your preference") {
			t.Errorf("up with the preference: %s", r)
		}
		if s := secrets(); !strings.Contains(s, "CLAUDE_OAUTH") || strings.Contains(s, "ANTHROPIC_FEDERATED") {
			t.Errorf("with the preference, the grant holds %s", s)
		}
		if r := alice.run(t, "", "up", E.repo, "--name", name, "--ttl", "20m", "--anthropic", "federated"); r.code != 0 {
			t.Errorf("up with the flag: %s", r)
		}
		if s := secrets(); !strings.Contains(s, "ANTHROPIC_FEDERATED") || strings.Contains(s, "CLAUDE_OAUTH") {
			t.Errorf("with --anthropic federated, the grant holds %s", s)
		}
	})

	t.Run("T116d angband logs: a user sees their own agents' decisions, and nothing of another's", func(t *testing.T) {
		// The control: Alice, her agent (its clone in T116a went through the gateway).
		r := alice.run(t, "", "logs", name, "--since", "30m", "--json")
		if r.code != 0 || !strings.Contains(r.stdout, `"msg":"allow"`) || !strings.Contains(r.stdout, aliceNS) {
			t.Fatalf("Alice's logs of her agent: %s", r)
		}
		// Bob asks about Alice's namespace: angband-logs' access review refuses.
		if r := bob.run(t, "", "-n", aliceNS, "logs", name, "--since", "30m"); r.code == 0 || strings.Contains(r.stdout, "allow") ||
			!strings.Contains(r.stderr+r.stdout, "forbidden") {
			t.Errorf("Bob reads Alice's decisions: %s", r)
		}
		// Neither reads angband-authz's pods' logs directly any more (7g decision 13).
		pods, err := E.kc.CoreV1().Pods(E.egress).List(bg(t), metav1.ListOptions{LabelSelector: "app=angband-authz"})
		if err != nil || len(pods.Items) == 0 {
			t.Fatalf("angband-authz's pods: %v", err)
		}
		if _, err := aliceKC.CoreV1().Pods(E.egress).GetLogs(pods.Items[0].Name, &corev1.PodLogOptions{}).DoRaw(bg(t)); !apierrors.IsForbidden(err) {
			t.Errorf("Alice reads angband-authz's log directly: %v", err)
		}
		// A token that isn't one, sent through the proxy by someone allowed to reach the service (the admin).
		res := E.kc.CoreV1().RESTClient().Get().Namespace(E.egress).Resource("services").Name("angband-logs:http").
			SubResource("proxy").Suffix(logsvc.Path).Param("namespace", aliceNS).SetHeader(logsvc.TokenHeader, "forged").Do(bg(t))
		var code int
		res.StatusCode(&code)
		// client-go's error on this path says "unknown"; the body is angband-logs' own Status.
		if body, err := res.Raw(); code != 403 || !strings.Contains(string(body), "not a valid token") || strings.Contains(string(body), `"msg":"allow"`) {
			t.Errorf("a forged token: %d %v %s", code, err, body)
		}
	})
}
