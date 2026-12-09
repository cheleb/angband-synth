package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	alice = "a11ce000-0000-4000-8000-000000000001"
	bob   = "b0b00000-0000-4000-8000-000000000002"
)

func usersValues(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "users.yaml")
	v := "users:\n- {id: " + alice + ", github: Alice, kube: {user: alice}}\n- {id: " + bob + ", github: bob, kube: {group: bobs}}\n"
	if err := os.WriteFile(f, []byte(v), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestUsers (plans/phase-7g-users.md, decisions 1-4, 15): each user gets their namespace, labelled for angband-authz
// and trust-manager, with the agents' policies and defaults; they're bound to drive agents there and nowhere else.
func TestUsers(t *testing.T) {
	objs := renderRaw(t, e2eValues, "-f", usersValues(t), "--set", "cluster.apiServer.ip=10.0.0.1")
	type key struct{ kind, ns, name string }
	have := map[key]map[string]any{}
	for _, o := range objs {
		ns, _ := dig(o, "metadata", "namespace").(string)
		name, _ := dig(o, "metadata", "name").(string)
		have[key{o["kind"].(string), ns, name}] = o
	}
	for _, id := range []string{alice, bob} {
		ns := "angband-u-" + id
		n := have[key{"Namespace", "", ns}]
		if n == nil {
			t.Fatalf("no namespace %s", ns)
		}
		if l := dig(n, "metadata", "labels").(map[string]any); l["angband.io/agents"] != "true" || l["angband.io/user"] != id ||
			l["pod-security.kubernetes.io/enforce"] != "restricted" || l["istio-injection"] != "disabled" {
			t.Errorf("%s: labels %v", ns, l)
		}
		for _, k := range []key{{"NetworkPolicy", ns, "default-deny-all"}, {"NetworkPolicy", ns, "agent-egress-gateway-and-dns"},
			{"ConfigMap", ns, "angband-agents"}, {"Role", ns, "angband-agent-operator"}, {"Role", ns, "angband-user"},
			{"RoleBinding", ns, "angband-agent-operator"}, {"RoleBinding", ns, "angband-user"},
			{"RoleBinding", "angband-egress", "angband-agent-logs-" + id}} {
			if have[k] == nil {
				t.Errorf("%s: no %v", id, k)
			}
		}
	}
	// Each binding names its own user only.
	for _, c := range []struct{ id, kind, name string }{{alice, "User", "alice"}, {bob, "Group", "bobs"}} {
		for _, k := range []key{{"RoleBinding", "angband-u-" + c.id, "angband-agent-operator"}, {"RoleBinding", "angband-egress", "angband-agent-logs-" + c.id}} {
			subs, _ := dig(have[k], "subjects").([]any)
			if len(subs) != 1 || dig(subs[0], "kind") != c.kind || dig(subs[0], "name") != c.name {
				t.Errorf("%v: subjects %v", k, subs)
			}
		}
	}
	// The shared namespace: the operator Role, bound to no one by the chart.
	for k := range have {
		if k.kind == "RoleBinding" && k.ns == "angband-agents" && dig(have[k], "roleRef", "name") == "angband-agent-operator" {
			t.Errorf("the chart binds angband-agent-operator in the shared namespace: %v", k)
		}
	}
	// The gateway admits every agents' namespace by label; angband-authz watches them by label.
	from := dig(have[key{"NetworkPolicy", "angband-egress", "gateway"}], "spec", "ingress", 0, "from", 0, "namespaceSelector", "matchLabels")
	if m, _ := from.(map[string]any); m["angband.io/agents"] != "true" {
		t.Errorf("the gateway admits %v", from)
	}
	if have[key{"ClusterRole", "", "angband-authz-pods"}] == nil || have[key{"ClusterRoleBinding", "", "angband-authz-pods"}] == nil {
		t.Error("angband-authz: no ClusterRole across the agents' namespaces")
	}
}

func TestUsersRefused(t *testing.T) {
	for name, c := range map[string]struct{ users, want string }{
		"not a UUID":         {"[{id: alice, github: a, kube: {user: a}}]", "want a lowercase UUID"},
		"an uppercase UUID":  {"[{id: A11CE000-0000-4000-8000-000000000001, github: a, kube: {user: a}}]", "want a lowercase UUID"},
		"the same id twice":  {"[{id: " + alice + ", github: a, kube: {user: a}}, {id: " + alice + ", github: b, kube: {user: b}}]", "twice"},
		"the same handle":    {"[{id: " + alice + ", github: Alice, kube: {user: a}}, {id: " + bob + ", github: alice, kube: {user: b}}]", "another user's"},
		"no handle":          {"[{id: " + alice + ", kube: {user: a}}]", "github"},
		"no kube subject":    {"[{id: " + alice + ", github: a}]", "exactly one of user and group"},
		"both kube subjects": {"[{id: " + alice + ", github: a, kube: {user: a, group: g}}]", "exactly one of user and group"},
	} {
		f := filepath.Join(t.TempDir(), "u.yaml")
		if err := os.WriteFile(f, []byte("users: "+c.users+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "-f", f, "--set", "cluster.apiServer.ip=10.0.0.1").CombinedOutput()
		if err == nil {
			t.Errorf("%s: rendered", name)
		} else if !strings.Contains(string(out), c.want) {
			t.Errorf("%s: %s", name, out)
		}
	}
}
