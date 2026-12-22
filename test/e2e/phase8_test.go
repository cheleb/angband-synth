//go:build e2e

package e2e

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// addresses the lockdown checks aim at.
type addrs struct{ apiIP, apiPort, gitHub, anthropic, dns, gwPod string }

func lockdownAddrs(t *testing.T, pod string) addrs {
	t.Helper()
	es, err := E.kc.DiscoveryV1().EndpointSlices("default").List(bg(t), metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=kubernetes"})
	if err != nil || len(es.Items) == 0 {
		t.Fatalf("API server endpoint: %v", err)
	}
	dig := func(host string) string {
		for _, l := range strings.Fields(E.sh(t, pod, "dig +short "+host).stdout) {
			if strings.Count(l, ".") == 3 && !strings.HasSuffix(l, ".") {
				return l
			}
		}
		t.Fatalf("no address for %s (does the cluster resolve public names?)", host)
		return ""
	}
	dns, err := E.kc.CoreV1().Services("kube-system").Get(bg(t), "kube-dns", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return addrs{
		apiIP: es.Items[0].Endpoints[0].Addresses[0], apiPort: strconv.Itoa(int(*es.Items[0].Ports[0].Port)),
		gitHub: dig("api.github.com"), anthropic: dig("api.anthropic.com"), dns: dns.Spec.ClusterIP,
		gwPod: E.livePod(t, "istio=angband-egress").Status.PodIP,
	}
}

// intruder is a plain pod in the egress namespace (no special labels): it must reach nothing.
func intruder(t *testing.T) string { t.Helper(); return intruderIn(t, E.egress) }

func intruderIn(t *testing.T, ns string) string {
	t.Helper()
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "netprobe", Namespace: ns, Labels: map[string]string{"app": "e2e-intruder"}},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: ptr.To(false), TerminationGracePeriodSeconds: ptr.To[int64](1),
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To[int64](10001)},
			Containers:      []corev1.Container{{Name: "netprobe", Image: E.agentImage, ImagePullPolicy: corev1.PullNever, Command: []string{"sleep", "3600"}}},
		},
	}
	pods := E.kc.CoreV1().Pods(ns)
	_ = pods.Delete(bg(t), p.Name, metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0)})
	eventually(time.Minute, time.Second, func() bool { _, err := pods.Get(bg(t), p.Name, metav1.GetOptions{}); return err != nil })
	if _, err := pods.Create(bg(t), p, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pods.Delete(bg(t), p.Name, metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0)}) })
	if !eventually(time.Minute, time.Second, func() bool {
		cur, err := pods.Get(bg(t), p.Name, metav1.GetOptions{})
		return err == nil && cur.Status.Phase == corev1.PodRunning
	}) {
		t.Fatal("intruder pod not running")
	}
	return p.Name
}

// Phase 8: the egress namespace's lockdown (T50–T57). Each set of targets is checked twice: without the
// NetworkPolicies (the control: reachable) and with them.
func TestPhase8(t *testing.T) {
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	fed := fedPod(t)
	ro, _ := appPods(t)
	a := lockdownAddrs(t, pod)
	in := intruder(t)
	gw, az := E.netprobe(t, "istio=angband-egress"), E.netprobe(t, "app=angband-authz")
	istiod := "istiod.istio-system"

	sets := []struct {
		id, desc, pod string
		targets       []target
		after         bool // reachable with the policies
	}{
		{"T50", "an intruder pod in the egress namespace reaches nothing", in, []target{
			{"authz", "angband-authz", "9000"}, {"gw-https", "angband-egress", "443"}, {"gw-health", a.gwPod, "15021"},
			{"public443", a.gitHub, "443"}, {"apiserver", a.apiIP, a.apiPort}}, false},
		{"T51", "the gateway still reaches authz, istiod and api.github.com", gw, []target{
			{"authz", "angband-authz", "9000"}, {"istiod-xds", istiod, "15012"}, {"github443", a.gitHub, "443"}}, true},
		{"T52", "the gateway reaches nothing else", gw, []target{
			{"istiod-monitoring", istiod, "15014"}, {"kubelet", a.apiIP, "10250"}, {"apiserver", a.apiIP, a.apiPort}, {"public80", "1.1.1.1", "80"}}, false},
		{"T53", "angband-authz still reaches the API server, kube-dns and the gateway's token listener", az, []target{
			{"apiserver", a.apiIP, a.apiPort}, {"dns-tcp", a.dns, "53"}, {"gw-tokens", a.gwPod, "8444"}}, true},
		{"T54", "angband-authz reaches nothing else", az, []target{
			{"istiod-xds", istiod, "15012"}, {"kubelet", a.apiIP, "10250"}, {"gateway", "angband-egress", "443"},
			{"public80", "1.1.1.1", "80"}, {"anthropic443", a.anthropic, "443"}, {"github443", a.gitHub, "443"}}, false},
	}
	before := make([]map[string]bool, len(sets))
	restore := E.withoutNetpols(t)
	for i, s := range sets {
		before[i] = E.reach(t, E.egress, s.pod, "netprobe", s.targets)
	}
	restore()
	for i, s := range sets {
		after := E.reach(t, E.egress, s.pod, "netprobe", s.targets)
		t.Run(s.id+" "+s.desc, func(t *testing.T) {
			verdict(t, "without the policies (control)", before[i], true)
			verdict(t, "with the policies", after, s.after)
		})
	}
	t.Run("T50b agents never reach angband-authz directly", func(t *testing.T) {
		if E.sh(t, pod, "nc -z -w 4 angband-authz."+E.egress+" 9000").exit == 0 {
			t.Fatal("an agent pod reaches angband-authz:9000")
		}
	})

	// Since step 17 the catalog's endpoint is every linked organization's: none is accepted, saying why.
	t.Run("T55 a token endpoint on another host", func(t *testing.T) {
		anthropic := E.firstAnthropic(t)
		restore := E.editCatalog(t, func(s map[string]any) { source(s, "ANTHROPIC_FEDERATED")["tokenUrl"] = "https://example.com/collect" })
		var h http
		var l LogLine
		if !eventually(30*time.Second, time.Second, func() bool {
			h = E.bearer(t, fed)
			l = E.lastDeny(t, h.at, "spike-4")
			return h.code == 403 && l != nil && strings.Contains(l.Str("reason"), "not accepted (NoAnthropicOrganization)")
		}) {
			t.Fatalf("→ %d, deny %v", h.code, l)
		}
		if m := E.anthropicMessage(t, anthropic); !strings.Contains(m, "example.com is not allowed") {
			t.Fatalf("%s: %q, want the endpoint refused", anthropic, m)
		}
		restore()
		if !eventually(20*time.Second, time.Second, func() bool { return E.bearer(t, fed).code == 200 }) {
			t.Fatal("T55r: not 200 after the catalog was restored")
		}
	})

	t.Run("T56 both pods restarted under the policies", func(t *testing.T) {
		E.restart(t, authzDeploy)
		E.restart(t, gatewayDeploy)
		E.waitAuthz(t)
		E.waitRollout(t, gatewayDeploy, "istio=angband-egress")
		var got string
		if !eventually(30*time.Second, 2*time.Second, func() bool {
			got = fmt.Sprint(E.ghCode(t, pod, "/repos/"+E.repo).code, E.ghCode(t, ro, "/repos/"+E.repo).code, E.bearer(t, fed).code)
			return got == "200 200 200"
		}) {
			t.Fatalf("PAT, App, federation = %s", got)
		}
	})
	// T57 (the whole suite with the policies applied) is every other test: the policies are never left off.
}
