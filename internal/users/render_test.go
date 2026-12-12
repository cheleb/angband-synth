package users

import (
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

const (
	aliceID = "a11ce000-0000-4000-8000-000000000001"
	testCfg = `
sharedNamespace: angband-agents
egressNamespace: angband-egress
copy: {configMaps: [angband-agents, angband-ca], networkPolicies: [default-deny-all]}
roles: {agents: angband-u-agents, preferences: angband-u-preferences}
gatewayRole: angband-agent-logs
controller: {serviceAccount: angband-controller, namespace: angband-agents, clusterRole: angband-u-controller}
personal: {keys: [CLAUDE_OAUTH, OTHER_KEY], env: e2e, store: angband-store, refreshInterval: 1m}
`
)

func alice() *v1alpha1.User {
	return &v1alpha1.User{ObjectMeta: metav1.ObjectMeta{Name: aliceID, UID: "uid-1"},
		Spec: v1alpha1.UserSpec{GitHubID: 1001, GitHub: "Alice", Kube: &v1alpha1.UserKube{User: "alice"}, State: v1alpha1.UserActive}}
}

func shared() Shared {
	cm := func(name string, data map[string]any) *unstructured.Unstructured {
		o := &unstructured.Unstructured{Object: map[string]any{"data": data}}
		o.SetGroupVersionKind(GVKConfigMap)
		o.SetNamespace("angband-agents")
		o.SetName(name)
		o.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "Helm"})
		return o
	}
	ca := cm("angband-ca", map[string]any{"ca.crt": "PEM"})
	ca.Object["binaryData"] = map[string]any{"ca.p12": "UDEy"}
	np := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"podSelector": map[string]any{}, "policyTypes": []any{"Ingress", "Egress"}}}}
	np.SetGroupVersionKind(GVKNetworkPolicy)
	np.SetName("default-deny-all")
	return Shared{
		ConfigMaps:      map[string]*unstructured.Unstructured{"angband-agents": cm("angband-agents", map[string]any{"config.yaml": "version: 4"}), "angband-ca": ca},
		NetworkPolicies: map[string]*unstructured.Unstructured{"default-deny-all": np},
	}
}

func TestParseConfig(t *testing.T) {
	c, err := ParseConfig([]byte(testCfg))
	if err != nil || c.Controller == nil || c.Personal == nil || len(c.Copy.ConfigMaps) != 2 {
		t.Fatalf("%+v %v", c, err)
	}
	for name, bad := range map[string]string{
		"unknown field": testCfg + "extra: 1\n",
		"no shared":     strings.Replace(testCfg, "sharedNamespace: angband-agents", "", 1),
		"controller":    strings.Replace(testCfg, "clusterRole: angband-u-controller", "", 1),
		"personal":      strings.Replace(testCfg, "env: e2e, ", "", 1),
	} {
		if _, err := ParseConfig([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestRender: what an active user gets, each owned by the User, labelled as theirs, never with the chart's labels.
func TestRender(t *testing.T) {
	c, _ := ParseConfig([]byte(testCfg))
	u := alice()
	ns := "angband-u-" + aliceID
	objs, missing := Render(u, c, shared())
	if len(missing) != 0 {
		t.Fatalf("missing %v", missing)
	}
	var got []string
	byName := map[string]*unstructured.Unstructured{}
	for _, o := range objs {
		k := o.GetKind() + " " + key(o)
		got = append(got, k)
		byName[k] = o
		if refs := o.GetOwnerReferences(); len(refs) != 1 || refs[0].Kind != "User" || refs[0].Name != aliceID || refs[0].UID != "uid-1" {
			t.Errorf("%s: owners %v", k, refs)
		}
		if l := o.GetLabels(); l[LabelUser] != aliceID || l["app.kubernetes.io/managed-by"] != Manager {
			t.Errorf("%s: labels %v", k, l)
		}
	}
	want := []string{
		"ConfigMap " + ns + "/angband-agents", "ConfigMap " + ns + "/angband-ca", "NetworkPolicy " + ns + "/default-deny-all",
		"RoleBinding " + ns + "/angband-u-agents", "RoleBinding " + ns + "/angband-u-preferences",
		"RoleBinding angband-egress/angband-agent-logs-" + aliceID, "RoleBinding " + ns + "/angband-u-controller",
		"ExternalSecret angband-egress/angband-user-" + aliceID + "-claude-oauth", "ExternalSecret angband-egress/angband-user-" + aliceID + "-other-key",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rendered\n%v\nwant\n%v", got, want)
	}
	ca := byName["ConfigMap "+ns+"/angband-ca"]
	if d, _, _ := unstructured.NestedString(ca.Object, "data", "ca.crt"); d != "PEM" {
		t.Errorf("ca.crt %q", d)
	}
	if d, _, _ := unstructured.NestedString(ca.Object, "binaryData", "ca.p12"); d != "UDEy" {
		t.Errorf("ca.p12 %q (the Java trust store)", d)
	}
	rb := byName["RoleBinding "+ns+"/angband-u-agents"]
	if r, _, _ := unstructured.NestedString(rb.Object, "roleRef", "kind"); r != "ClusterRole" {
		t.Errorf("roleRef kind %s", r)
	}
	if s := rb.Object["subjects"].([]any)[0].(map[string]any); s["kind"] != "User" || s["name"] != "alice" {
		t.Errorf("subject %v", s)
	}
	if s := byName["RoleBinding "+ns+"/angband-u-controller"].Object["subjects"].([]any)[0].(map[string]any); s["kind"] != "ServiceAccount" || s["namespace"] != "angband-agents" {
		t.Errorf("controller's subject %v", s)
	}
	if r, _, _ := unstructured.NestedString(byName["RoleBinding angband-egress/angband-agent-logs-"+aliceID].Object, "roleRef", "kind"); r != "Role" {
		t.Errorf("the gateway's binding: roleRef kind %s", r)
	}
	es := byName["ExternalSecret angband-egress/angband-user-"+aliceID+"-claude-oauth"]
	if k, _, _ := unstructured.NestedSlice(es.Object, "spec", "data"); len(k) != 1 || k[0].(map[string]any)["remoteRef"].(map[string]any)["key"] != "e2e/users/"+aliceID+"/CLAUDE_OAUTH" {
		t.Errorf("remoteRef %v", k)
	}
	if p, _, _ := unstructured.NestedString(es.Object, "spec", "target", "deletionPolicy"); p != "Delete" {
		t.Errorf("deletionPolicy %s", p)
	}

	n := Namespace(u)
	if n.GetName() != ns || n.GetOwnerReferences() != nil {
		t.Errorf("namespace %s, owners %v (deleting the User keeps it)", n.GetName(), n.GetOwnerReferences())
	}
	if l := n.GetLabels(); l[LabelUser] != aliceID || l["angband.io/agents"] != "true" || l["pod-security.kubernetes.io/enforce"] != "restricted" || l["istio-injection"] != "disabled" {
		t.Errorf("namespace labels %v", l)
	}
}

func TestRenderMissingAndOptional(t *testing.T) {
	c, _ := ParseConfig([]byte(testCfg))
	c.Controller, c.Personal = nil, nil
	s := shared()
	delete(s.ConfigMaps, "angband-ca")
	objs, missing := Render(alice(), c, s)
	if !slices.Equal(missing, []string{"ConfigMap angband-agents/angband-ca"}) {
		t.Errorf("missing %v", missing)
	}
	for _, o := range objs {
		if o.GetKind() == "ExternalSecret" || o.GetName() == "angband-u-controller" || o.GetName() == "angband-ca" {
			t.Errorf("rendered %s %s", o.GetKind(), o.GetName())
		}
	}
}

func TestSubject(t *testing.T) {
	u := alice()
	u.Spec.Kube = &v1alpha1.UserKube{Group: "alices"}
	if s := Subject(u); s["kind"] != "Group" || s["name"] != "alices" {
		t.Errorf("group: %v", s)
	}
	u.Spec.Kube = nil
	if s := Subject(u); s["kind"] != "User" || s["name"] != "angband:user:"+aliceID {
		t.Errorf("no kube subject: %v (want the name angband-api impersonates)", s)
	}
	if SecretName(aliceID, "CLAUDE_OAUTH") != "angband-user-"+aliceID+"-claude-oauth" {
		t.Error(SecretName(aliceID, "CLAUDE_OAUTH"))
	}
}
