//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// The images agents may run (plans/agent-image-list.md, step A): each inspected by a pod that reaches nothing, from the
// registries allowed only, added by an admin only (T168).
func TestAgentImages(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the images are the tests' own")
	}
	const ns = "angband-images"
	images := E.dyn.Resource(v1alpha1.AgentImageResource)
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	name := func(short string) string {
		full, err := agent.FullImage(short)
		if err != nil {
			t.Fatal(err)
		}
		return agent.ImageObjectName(full)
	}
	const added, noContract, noShell = "angband-e2e-agent-added:e2e", "angband-e2e-jdk:e2e", "angband-authz:e2e"
	forget := func() {
		for _, i := range []string{added, noContract, noShell, "angband-e2e-agent-none:e2e", "library-evil/x:1"} {
			_ = images.Delete(context.Background(), name(i), metav1.DeleteOptions{})
		}
	}
	forget()
	t.Cleanup(forget)
	as := func(user string, groups ...string) *rest.Config {
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: append(groups, "system:authenticated")}
		return cfg
	}
	// state is "ready antigravity,claude", or "refused: why" once it's inspected.
	state := func(short string) string {
		u, err := images.Get(context.Background(), name(short), metav1.GetOptions{})
		if err != nil {
			return err.Error()
		}
		conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
		for _, x := range conds {
			m, ok := x.(map[string]any)
			if !ok || m["type"] != "Ready" || m["observedGeneration"] != u.GetGeneration() {
				continue
			}
			switch m["status"] {
			case "True":
				h, _, _ := unstructured.NestedStringSlice(u.Object, "status", "harnesses")
				return "ready " + strings.Join(h, ",")
			case "False":
				return fmt.Sprintf("refused: %v: %v", m["reason"], m["message"])
			}
		}
		return ""
	}

	t.Run("T168a the configuration's images are listed, each with what it has", func(t *testing.T) {
		for image, want := range map[string]string{
			"angband-e2e-agent:e2e":                     "ready claude",
			"angband-e2e-agent-harness-both:e2e":        "ready antigravity,claude",
			"angband-e2e-agent-harness-antigravity:e2e": "ready antigravity",
			"angband-e2e-agent-version-1:e2e":           "refused: NotAnAgentImage: its image follows contract version 1, which names no harness",
			"angband-e2e-agent-broken-contract:e2e":     "refused: NotAnAgentImage: its image declares no agent image contract",
			"angband-e2e-agent-broken-version:e2e":      "refused: NotAnAgentImage: ",
		} {
			var got string
			if !eventually(2*time.Minute, time.Second, func() bool { got = state(image); return strings.HasPrefix(got, want) }) {
				t.Errorf("%s: %q, want %q", image, got, want)
			}
		}
	})

	t.Run("T168b Alice adds one: ready, with its harnesses and digest; Bob can't, and reads the list", func(t *testing.T) {
		if r := bob.run(t, "", "images", "add", added); r.code == 0 || !strings.Contains(r.stderr, "only an Angband admin") {
			t.Errorf("Bob adds: %s", r)
		}
		r := alice.run(t, "", "images", "add", added)
		if r.code != 0 || !strings.Contains(r.stdout, "docker.io/library/"+added+": ready, with antigravity, claude") {
			t.Fatalf("Alice adds: %s", r)
		}
		u, err := images.Get(bg(t), name(added), metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if d, _, _ := unstructured.NestedString(u.Object, "status", "digest"); !strings.HasPrefix(d, "sha256:") {
			t.Errorf("its digest: %q", d)
		}
		if r := bob.run(t, "", "images"); r.code != 0 || !strings.Contains(r.stdout, added) {
			t.Errorf("Bob's list: %s", r)
		}
	})

	t.Run("T168c refused, saying why: no contract, no shell, not there", func(t *testing.T) {
		for image, want := range map[string]string{noContract: "declares no agent image contract", noShell: "has no sh", "angband-e2e-agent-none:e2e": "refused ("} {
			if r := alice.run(t, "", "images", "add", image); r.code == 0 || !strings.Contains(r.stdout, "refused (") || !strings.Contains(r.stdout, want) {
				t.Errorf("%s: %s, want %q", image, r, want)
			}
		}
	})

	t.Run("T168d a registry that isn't allowed is refused, a near miss too, with kubectl as well", func(t *testing.T) {
		for _, image := range []string{"ghcr.io/x/y:1", "library-evil/x:1", "docker.io.evil.test/library/x:1"} {
			if r := alice.run(t, "", "images", "add", image); r.code == 0 || !strings.Contains(r.stderr, "none of the registries allowed") {
				t.Errorf("%s: %s", image, r)
			}
			full, _ := agent.FullImage(image)
			_, err := images.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentImage",
				"metadata": map[string]any{"name": "t168"}, "spec": map[string]any{"image": full}}}, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
			if err == nil || !strings.Contains(err.Error(), "none of the registries allowed") {
				t.Errorf("%s, an operator's: %v", image, err)
			}
		}
	})

	t.Run("T168e inspected again; the configuration's isn't removed, nor changed by an admin; one added is", func(t *testing.T) {
		if r := alice.run(t, "", "images", "inspect", added); r.code != 0 || !strings.Contains(r.stdout, "ready") {
			t.Errorf("again: %s", r)
		}
		if r := alice.run(t, "", "images", "remove", "angband-e2e-agent:e2e", "--yes"); r.code == 0 || !strings.Contains(r.stderr, "wasn't added here") {
			t.Errorf("the configuration's: %s", r)
		}
		// Not through the API's own checks: Alice's rights, as the API uses them.
		asAlice, err := dynamic.NewForConfig(as("angband:user:" + aliceID))
		if err != nil {
			t.Fatal(err)
		}
		theirs := asAlice.Resource(v1alpha1.AgentImageResource)
		if err := theirs.Delete(bg(t), name("angband-e2e-agent:e2e"), metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}}); err == nil || !strings.Contains(err.Error(), "is removed there") {
			t.Errorf("the policy, a removal: %v", err)
		}
		if _, err := theirs.Patch(bg(t), name("angband-e2e-agent:e2e"), types.MergePatchType, []byte(`{"metadata":{"labels":{"angband.io/created-by":"angband-api"}}}`),
			metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}}); err == nil || !strings.Contains(err.Error(), "only be inspected again") {
			t.Errorf("the policy, a label: %v", err)
		}
		if _, err := theirs.Patch(bg(t), name(added), types.MergePatchType, []byte(`{"status":{"harnesses":["claude"]}}`), metav1.PatchOptions{}, "status"); !apierrors.IsForbidden(err) {
			t.Errorf("an admin writes what an image has: %v", err)
		}
		if r := alice.run(t, "", "images", "remove", added, "--yes"); r.code != 0 {
			t.Errorf("removed: %s", r)
		}
		if _, err := images.Get(bg(t), name(added), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("after its removal: %v", err)
		}
	})

	// A pod as angband-users starts them, but one that stays, on an image with a prober.
	pod := func(edit func(*corev1.Pod)) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "t168-probe", Namespace: ns, Labels: map[string]string{"app": "angband-image-inspection"}},
			Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, ActiveDeadlineSeconds: ptr.To[int64](300), AutomountServiceAccountToken: ptr.To(false),
				SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To[int64](10001), SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
				Containers: []corev1.Container{{Name: "inspection", Image: E.agentImage, ImagePullPolicy: corev1.PullNever, Command: []string{"sleep", "300"},
					SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}}}}}
		if edit != nil {
			edit(p)
		}
		return p
	}
	users, err := kubernetes.NewForConfig(as("system:serviceaccount:"+E.egress+":angband-users", "system:serviceaccounts"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("T168f nobody else starts a pod there, and angband-users none with anything in it", func(t *testing.T) {
		dry := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
		if _, err := E.kc.CoreV1().Pods(ns).Create(bg(t), pod(nil), dry); err == nil || !strings.Contains(err.Error(), "inspections of agent images run here") {
			t.Errorf("a cluster admin's pod: %v", err)
		}
		if _, err := users.CoreV1().Pods(ns).Create(bg(t), pod(nil), dry); err != nil {
			t.Errorf("the control, angband-users': %v", err)
		}
		for what, edit := range map[string]func(*corev1.Pod){
			"a token": func(p *corev1.Pod) { p.Spec.AutomountServiceAccountToken = nil },
			"a volume": func(p *corev1.Pod) {
				p.Spec.Volumes = []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
			},
			"a variable": func(p *corev1.Pod) { p.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "A", Value: "b"}} },
			"no end":     func(p *corev1.Pod) { p.Spec.ActiveDeadlineSeconds = nil },
		} {
			if _, err := users.CoreV1().Pods(ns).Create(bg(t), pod(edit), dry); err == nil {
				t.Errorf("angband-users' pod with %s: taken", what)
			}
		}
		if _, err := users.CoreV1().Pods(E.ns).Create(bg(t), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "t168", Namespace: E.ns}, Spec: pod(nil).Spec}, dry); !apierrors.IsForbidden(err) {
			t.Errorf("angband-users' pod in the agents' namespace: %v, want forbidden", err)
		}
	})

	t.Run("T168g an inspection's pod reaches nothing", func(t *testing.T) {
		es, err := E.kc.DiscoveryV1().EndpointSlices("default").List(bg(t), metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=kubernetes"})
		if err != nil || len(es.Items) == 0 || len(es.Items[0].Endpoints) == 0 {
			t.Fatalf("the API server's EndpointSlice: %v", err)
		}
		dns, err := E.kc.CoreV1().Services("kube-system").Get(bg(t), "kube-dns", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		gone := func() {
			_ = E.kc.CoreV1().Pods(ns).Delete(context.Background(), "t168-probe", metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0)})
		}
		gone()
		t.Cleanup(gone)
		if !eventually(30*time.Second, time.Second, func() bool {
			_, err = users.CoreV1().Pods(ns).Create(context.Background(), pod(nil), metav1.CreateOptions{})
			return err == nil
		}) {
			t.Fatal(err)
		}
		E.livePodIn(t, ns, "app=angband-image-inspection")
		targets := []target{
			{"the API server", es.Items[0].Endpoints[0].Addresses[0], fmt.Sprint(*es.Items[0].Ports[0].Port)},
			{"DNS", dns.Spec.ClusterIP, "53"},
		}
		// A new pod's policies may be enforced a moment after it runs.
		var got map[string]bool
		eventually(30*time.Second, 2*time.Second, func() bool {
			got = E.reach(t, ns, "t168-probe", "inspection", targets)
			return !got["the API server"] && !got["DNS"]
		})
		verdict(t, "from an inspection", got, false)
		// The control: both answer angband-authz, which has the rules for them.
		verdict(t, "from angband-authz, control", E.reach(t, E.egress, E.netprobe(t, "app=angband-authz"), "netprobe", targets), true)
	})
}
