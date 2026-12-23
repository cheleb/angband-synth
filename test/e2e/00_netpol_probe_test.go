//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
)

// probeOK: the NetworkPolicy probe passed. Every test needs it (agent() checks): on a cluster that doesn't
// enforce NetworkPolicy, the lockdown tests would pass or fail for the wrong reasons.
var probeOK bool

// TestNetworkPolicyProbe runs first: Go runs the tests file by file, in the order of the files' names, and this
// file's name sorts first (both halves of test/e2e/shard.sh run it). In the agents' namespace, a probe
// pod (the agents' policies select every pod) must not reach the API server's endpoint; an allow policy for that
// pod alone must open it, and its removal close it again. Policies are additive, so the probe adds an allow
// rather than a deny.
func TestNetworkPolicyProbe(t *testing.T) {
	es, err := E.kc.DiscoveryV1().EndpointSlices("default").List(bg(t), metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=kubernetes"})
	if err != nil || len(es.Items) == 0 || len(es.Items[0].Endpoints) == 0 {
		t.Fatalf("the API server's EndpointSlice: %v", err)
	}
	ip, port := es.Items[0].Endpoints[0].Addresses[0], *es.Items[0].Ports[0].Port
	pod := E.agentPod(t, "netpol-probe", "", agentOpts{noLabel: true})
	pod.Labels["app"] = "netpol-probe"
	E.deletePod(t, pod.Name)
	if _, err := E.kc.CoreV1().Pods(E.ns).Create(bg(t), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { E.deletePod(t, pod.Name) })
	E.waitReady(t, pod.Name)
	reach := func() bool { return E.sh(t, pod.Name, fmt.Sprintf("nc -z -w 4 %s %d", ip, port)).exit == 0 }

	// A new pod's policies may be enforced a moment after it is Ready (the CNI programs them on its own time): wait for
	// it, as for the allow policy below. Never closed within the wait: not enforced.
	if !eventually(30*time.Second, 2*time.Second, func() bool { return !reach() }) {
		t.Fatalf("the probe reaches the API server (%s:%d) under the agents' policies: NetworkPolicy isn't enforced", ip, port)
	}
	np := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "e2e-probe-allow", Namespace: E.ns},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "netpol-probe"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: ip + "/32"}}},
				Ports: []networkingv1.NetworkPolicyPort{{Port: ptr.To(intstr.FromInt32(port))}},
			}},
		},
	}
	nps := E.kc.NetworkingV1().NetworkPolicies(E.ns)
	if _, err := nps.Create(bg(t), np, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	removed := false
	remove := func() {
		if !removed {
			removed = true
			_ = nps.Delete(bg(t), np.Name, metav1.DeleteOptions{})
		}
	}
	t.Cleanup(remove)
	if !eventually(30*time.Second, 2*time.Second, reach) {
		t.Fatal("an allow policy for the probe doesn't open the API server: NetworkPolicy isn't enforced as written")
	}
	remove()
	if !eventually(30*time.Second, 2*time.Second, func() bool { return !reach() }) {
		t.Fatal("the probe still reaches the API server after the allow policy was removed")
	}
	probeOK = true
}
