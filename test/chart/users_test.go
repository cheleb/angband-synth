package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/users"
)

const (
	alice = "a11ce000-0000-4000-8000-000000000001"
	bob   = "b0b00000-0000-4000-8000-000000000002"
)

func usersValues(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "users.yaml")
	v := "users:\n- {id: " + alice + ", github: Alice, githubId: 1001, kube: {user: alice}}\n- {id: " + bob + ", github: bob, githubId: 123456789, kube: {group: bobs}}\n"
	if err := os.WriteFile(f, []byte(v), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestUsers (plans/phase-7g-users.md, decisions 1-4, 15; phase 8, step 5a): each user is a User, active, from which
// angband-users renders the namespace and the bindings (TestUsersParity checks what it renders). The chart defines
// the rules it binds, as ClusterRoles, and lets angband-users bind those only.
func TestUsers(t *testing.T) {
	objs := renderRaw(t, e2eValues, "-f", usersValues(t), "--set", "cluster.apiServer.ip=10.0.0.1")
	type key struct{ kind, ns, name string }
	have := map[key]map[string]any{}
	for _, o := range objs {
		ns, _ := dig(o, "metadata", "namespace").(string)
		name, _ := dig(o, "metadata", "name").(string)
		have[key{o["kind"].(string), ns, name}] = o
	}
	for _, c := range []struct {
		id, github string
		gid        float64
		kube       map[string]any
	}{{alice, "Alice", 1001, map[string]any{"user": "alice"}}, {bob, "bob", 123456789, map[string]any{"group": "bobs"}}} {
		u := have[key{"User", "", c.id}]
		if u == nil {
			t.Fatalf("no User %s", c.id)
		}
		if dig(u, "spec", "github") != c.github || dig(u, "spec", "githubId") != c.gid || dig(u, "spec", "state") != "active" ||
			!reflect.DeepEqual(dig(u, "spec", "kube"), c.kube) {
			t.Errorf("User %s: %v", c.id, dig(u, "spec"))
		}
	}
	for _, r := range []string{"angband-u-agents", "angband-u-preferences", "angband-u-controller"} {
		if have[key{"ClusterRole", "", r}] == nil {
			t.Errorf("no ClusterRole %s", r)
		}
	}
	// trust-manager writes the CA bundle to the shared namespace only: angband-users owns the users' copies, and an
	// object has one controller.
	sel, _ := dig(have[key{"Bundle", "", "angband-ca"}], "spec", "target", "namespaceSelector", "matchLabels").(map[string]any)
	if len(sel) == 0 {
		t.Error("the Bundle angband-ca selects every namespace")
	}
	shared, _ := dig(have[key{"Namespace", "", "angband-agents"}], "metadata", "labels").(map[string]any)
	theirs := users.Namespace(&v1alpha1.User{ObjectMeta: metav1.ObjectMeta{Name: alice}}).GetLabels()
	inShared, inTheirs := true, true
	for k, v := range sel {
		inShared = inShared && shared[k] == v
		inTheirs = inTheirs && theirs[k] == v
	}
	if !inShared || inTheirs {
		t.Errorf("the Bundle's selector %v: selects the shared namespace %v (want true), a user's %v (want false)", sel, inShared, inTheirs)
	}
	// angband-users binds those and nothing else, and writes no Role.
	ur := have[key{"ClusterRole", "", "angband-users"}]
	for _, r := range dig(ur, "rules").([]any) {
		for _, v := range dig(r, "verbs").([]any) {
			if v == "bind" && !reflect.DeepEqual(dig(r, "resourceNames"), []any{"angband-u-agents", "angband-u-preferences", "angband-u-controller"}) ||
				v == "escalate" || v == "*" {
				t.Errorf("angband-users may %s %v", v, dig(r, "resourceNames"))
			}
		}
		for _, res := range dig(r, "resources").([]any) {
			if res == "roles" || res == "clusterroles" && !reflect.DeepEqual(dig(r, "verbs"), []any{"bind"}) {
				t.Errorf("angband-users may write %v: %v", res, dig(r, "verbs"))
			}
		}
	}
	if d := have[key{"Deployment", "angband-egress", "angband-users"}]; d == nil {
		t.Error("angband-users doesn't run in the egress namespace")
	}
	if p := have[key{"ValidatingAdmissionPolicy", "", "angband-users"}]; p == nil || have[key{"ValidatingAdmissionPolicyBinding", "", "angband-users"}] == nil {
		t.Error("no admission policy on angband-users' writes")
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
		"not a UUID":         {"[{id: alice, github: a, githubId: 1, kube: {user: a}}]", "want a lowercase UUID"},
		"an uppercase UUID":  {"[{id: A11CE000-0000-4000-8000-000000000001, github: a, githubId: 1, kube: {user: a}}]", "want a lowercase UUID"},
		"the same id twice":  {"[{id: " + alice + ", github: a, githubId: 1, kube: {user: a}}, {id: " + alice + ", github: b, githubId: 2, kube: {user: b}}]", "twice"},
		"the same handle":    {"[{id: " + alice + ", github: Alice, githubId: 1, kube: {user: a}}, {id: " + bob + ", github: alice, githubId: 2, kube: {user: b}}]", "another user's"},
		"no handle":          {"[{id: " + alice + ", githubId: 1, kube: {user: a}}]", "github"},
		"no kube subject":    {"[{id: " + alice + ", github: a, githubId: 1}]", "exactly one of user and group"},
		"both kube subjects": {"[{id: " + alice + ", github: a, githubId: 1, kube: {user: a, group: g}}]", "exactly one of user and group"},
		"no githubId":        {"[{id: " + alice + ", github: a, kube: {user: a}}]", "githubId is required"},
	} {
		f := filepath.Join(t.TempDir(), "u.yaml")
		if err := os.WriteFile(f, []byte("users: "+c.users+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "-f", f, "--set", "cluster.apiServer.ip=10.0.0.1", "--set", "api.enabled=false").CombinedOutput()
		if err == nil {
			t.Errorf("%s: rendered", name)
		} else if !strings.Contains(string(out), c.want) {
			t.Errorf("%s: %s", name, out)
		}
	}
}

// TestPersonalSecrets (plans/phase-7g-users.md, decision 5): each user's personal values have their own ExternalSecret
// in the egress namespace (never the user's), made by angband-users (its configuration says which keys, from which
// store), and angband-authz mounts them under users/<id>/<KEY>, optionally.
func TestPersonalSecrets(t *testing.T) {
	objs := renderRaw(t, e2eValues, "-f", usersValues(t), "--set", "cluster.apiServer.ip=10.0.0.1")
	var mounted []any
	ess := map[string]map[string]any{}
	for _, o := range objs {
		switch name, _ := dig(o, "metadata", "name").(string); {
		case o["kind"] == "ExternalSecret" && strings.HasPrefix(name, "angband-user-"):
			t.Errorf("the chart renders %s: angband-users' now", name)
		case o["kind"] == "ConfigMap" && name == "angband-users":
			cfg, err := users.ParseConfig([]byte(dig(o, "data", "config.yaml").(string)))
			if err != nil {
				t.Fatal(err)
			}
			if p := cfg.Personal; p == nil || !reflect.DeepEqual(p.Keys, []string{"CLAUDE_OAUTH"}) || p.Env != "e2e" || p.Store != "angband-store" || cfg.EgressNamespace != "angband-egress" {
				t.Errorf("angband-users' personal secrets: %+v", p)
			}
			for _, id := range []string{alice, bob} {
				u := &v1alpha1.User{ObjectMeta: metav1.ObjectMeta{Name: id}}
				for _, es := range users.ExternalSecrets(u, cfg) {
					ess[es.GetName()] = es.Object
				}
			}
		case o["kind"] == "Deployment" && name == "angband-authz":
			for _, v := range dig(o, "spec", "template", "spec", "volumes").([]any) {
				if dig(v, "name") == "secrets" {
					mounted = dig(v, "projected", "sources").([]any)
				}
			}
		}
	}
	for _, id := range []string{alice, bob} {
		name := "angband-user-" + id + "-claude-oauth"
		es := ess[name]
		if es == nil {
			t.Fatalf("no ExternalSecret %s (have %v)", name, len(ess))
		}
		data := dig(es, "spec", "data").([]any)
		if len(data) != 1 || dig(data[0], "secretKey") != "CLAUDE_OAUTH" || dig(data[0], "remoteRef", "key") != "e2e/users/"+id+"/CLAUDE_OAUTH" ||
			dig(es, "spec", "target", "name") != name || dig(es, "spec", "target", "deletionPolicy") != "Delete" {
			t.Errorf("%s: %v", name, dig(es, "spec"))
		}
		found := false
		for _, s := range mounted {
			if dig(s, "secret", "name") == name {
				found = true
				items := dig(s, "secret", "items").([]any)
				if dig(s, "secret", "optional") != true || len(items) != 1 || dig(items[0], "path") != "users/"+id+"/CLAUDE_OAUTH" {
					t.Errorf("%s mounted as %v", name, s)
				}
			}
		}
		if !found {
			t.Errorf("angband-authz doesn't mount %s", name)
		}
	}
	if len(ess) != 2 {
		t.Errorf("%d users' ExternalSecrets, want 2", len(ess))
	}
	// The environment's own values first, required.
	if len(mounted) == 0 || dig(mounted[0], "secret", "name") != "angband-real-secrets" || dig(mounted[0], "secret", "optional") != nil {
		t.Errorf("the environment's Secret: %v", mounted)
	}
}

func TestPersonalSecretsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		set  []string
		want string
	}{
		"personal and shared": {[]string{"secretStore.keys={CLAUDE_OAUTH}"}, "is in keys and personalKeys"},
		"not listed":          {[]string{"secretStore.personalKeys=null"}, "CLAUDE_OAUTH is a personal secret (scope user), but not in secretStore.personalKeys"},
		"listed, not personal": {[]string{"secretStore.personalKeys={CLAUDE_OAUTH,GITHUB_TOKEN}", "secretStore.keys={ANTHROPIC_API_KEY}"},
			"the catalog's GITHUB_TOKEN is not scope user"},
		"not a key": {[]string{"secretStore.personalKeys={claude}"}, `"claude" is not a key`},
	} {
		args := []string{"template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1"}
		for _, s := range c.set {
			args = append(args, "--set", s)
		}
		out, err := exec.Command("helm", args...).CombinedOutput()
		if err == nil {
			t.Errorf("%s: rendered", name)
		} else if !strings.Contains(string(out), c.want) {
			t.Errorf("%s: %s", name, out)
		}
	}
}
