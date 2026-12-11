package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/internal/api"
)

// angband-api (plans/phase-8-api-and-web.md, step 2): off unless asked for; when on, it may impersonate the users'
// subjects and no one else, its configuration is one the API accepts, it is reached only through its ingress gateway,
// and it reaches GitHub only through the egress gateway's pass-through listener.

func TestAPIOffByDefault(t *testing.T) {
	for _, o := range renderRaw(t, "../../deploy/values/kind.yaml", "--set", "cluster.apiServer.ip=10.0.0.1") {
		n, ns := str(dig(o, "metadata", "name")), str(dig(o, "metadata", "namespace"))
		if strings.HasPrefix(n, "angband-api") || strings.HasPrefix(n, "angband-ingress") || ns == "angband-api" || ns == "angband-ingress" {
			t.Errorf("%s %s/%s rendered with the API off", o["kind"], ns, n)
		}
		if o["kind"] == "VirtualService" && n == "token-endpoints" && slices.Contains(strs(dig(o, "spec", "hosts")), "github.com") {
			t.Error("github.com passed through on 8444 with the API off")
		}
	}
}

func strs(v any) []string {
	var out []string
	l, _ := v.([]any)
	for _, s := range l {
		out = append(out, str(s))
	}
	return out
}

type objKey struct{ kind, ns, name string }

func apiObjects(t *testing.T, extra ...string) map[objKey]map[string]any {
	t.Helper()
	objs := map[objKey]map[string]any{}
	for _, o := range renderRaw(t, e2eValues, append([]string{"--set", "cluster.apiServer.ip=10.0.0.1"}, extra...)...) {
		objs[objKey{str(o["kind"]), str(dig(o, "metadata", "namespace")), str(dig(o, "metadata", "name"))}] = o
	}
	return objs
}

func TestAPIOn(t *testing.T) {
	objs := apiObjects(t)
	for _, k := range []objKey{
		{"Namespace", "", "angband-api"}, {"Namespace", "", "angband-ingress"},
		{"ServiceAccount", "angband-api", "angband-api"}, {"ConfigMap", "angband-api", "angband-api"},
		{"Deployment", "angband-api", "angband-api"}, {"Service", "angband-api", "angband-api"},
		{"Certificate", "angband-api", "angband-api-signing"}, {"Certificate", "angband-ingress", "angband-api-tls"},
		{"ClusterRole", "", "angband-api-impersonate"}, {"Role", "angband-egress", "angband-api"},
		{"Deployment", "angband-ingress", "angband-ingress"}, {"Gateway", "angband-ingress", "angband-ingress"},
		{"VirtualService", "angband-ingress", "angband-api"},
		{"NetworkPolicy", "angband-api", "default-deny-all"}, {"NetworkPolicy", "angband-api", "angband-api"},
		{"NetworkPolicy", "angband-ingress", "default-deny-all"}, {"NetworkPolicy", "angband-ingress", "gateway"},
	} {
		if objs[k] == nil {
			t.Errorf("missing %v", k)
		}
	}
	// Its namespace: Pod Security restricted, outside the mesh.
	ns := objs[objKey{"Namespace", "", "angband-api"}]
	if l := dig(ns, "metadata", "labels"); dig(l, "pod-security.kubernetes.io/enforce") != "restricted" || dig(l, "istio-injection") != "disabled" {
		t.Errorf("angband-api's namespace labels: %v", l)
	}
	// The configuration is one the API accepts, with every user of the chart.
	cfg, err := api.ParseConfig([]byte(str(dig(objs[objKey{"ConfigMap", "angband-api", "angband-api"}], "data", "config.yaml"))))
	if err != nil {
		t.Fatalf("the API refuses the chart's configuration: %v", err)
	}
	if len(cfg.Users) != 3 || cfg.UserByGitHubID(90001) == nil || cfg.GitHub.ClientID == "" || len(cfg.PersonalSecrets) != 1 {
		t.Errorf("configuration: %+v", cfg)
	}
	// The ingress routes the API's name to the API, and nothing else.
	vs := objs[objKey{"VirtualService", "angband-ingress", "angband-api"}]
	if h := strs(dig(vs, "spec", "hosts")); !slices.Equal(h, []string{"api.angband-e2e.test"}) {
		t.Errorf("ingress hosts %v", h)
	}
	if d := dig(vs, "spec", "http", 0, "route", 0, "destination", "host"); d != "angband-api.angband-api.svc.cluster.local" || dig(vs, "spec", "http", 1) != nil {
		t.Errorf("ingress routes: %v", dig(vs, "spec", "http"))
	}
	// GitHub through the egress gateway: both hosts passed through on 8444, the API allowed in there.
	te := objs[objKey{"VirtualService", "angband-egress", "token-endpoints"}]
	for _, h := range []string{"github.com", "api.github.com"} {
		if !slices.Contains(strs(dig(te, "spec", "hosts")), h) {
			t.Errorf("%s isn't passed through on 8444", h)
		}
	}
	env := map[string]string{}
	for _, e := range dig(objs[objKey{"Deployment", "angband-api", "angband-api"}], "spec", "template", "spec", "containers", 0, "env").([]any) {
		env[str(dig(e, "name"))] = str(dig(e, "value"))
	}
	if env["ANGBAND_EGRESS"] != "angband-egress-internal.angband-egress.svc.cluster.local:8444" {
		t.Errorf("ANGBAND_EGRESS = %q", env["ANGBAND_EGRESS"])
	}
	gw := objs[objKey{"NetworkPolicy", "angband-egress", "gateway"}]
	found := false
	for _, r := range dig(gw, "spec", "ingress").([]any) {
		for _, f := range dig(r, "from").([]any) {
			if dig(f, "podSelector", "matchLabels", "app") == "angband-api" && dig(f, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name") == "angband-api" {
				found = true
			}
		}
	}
	if !found {
		t.Error("the egress gateway doesn't let angband-api in")
	}
	// No internet for the API itself: DNS, the API server and the egress gateway only.
	for _, r := range dig(objs[objKey{"NetworkPolicy", "angband-api", "angband-api"}], "spec", "egress").([]any) {
		if c := str(dig(r, "to", 0, "ipBlock", "cidr")); c != "" && c != "10.0.0.1/32" {
			t.Errorf("angband-api may reach %s", c)
		}
	}
}

// Impersonation (decision 9): exactly the users' subjects, by name. A group user is impersonated as
// angband-api:<id> in their group; ServiceAccounts in their own namespace.
func TestAPIImpersonation(t *testing.T) {
	objs := apiObjects(t, "-f", usersValues(t))
	cr := objs[objKey{"ClusterRole", "", "angband-api-impersonate"}]
	want := map[string][]string{"users": {"alice", "angband-api:" + bob}, "groups": {"bobs"}}
	got := map[string][]string{}
	for _, r := range dig(cr, "rules").([]any) {
		if v := strs(dig(r, "verbs")); !slices.Equal(v, []string{"impersonate"}) {
			t.Errorf("verbs %v", v)
		}
		names := strs(dig(r, "resourceNames"))
		if len(names) == 0 {
			t.Errorf("a rule without resourceNames impersonates anyone: %v", r)
		}
		for _, res := range strs(dig(r, "resources")) {
			got[res] = append(got[res], names...)
		}
	}
	if len(got) != len(want) || !slices.Equal(got["users"], want["users"]) || !slices.Equal(got["groups"], want["groups"]) {
		t.Errorf("impersonates %v, want %v", got, want)
	}
	cfg, err := api.ParseConfig([]byte(str(dig(objs[objKey{"ConfigMap", "angband-api", "angband-api"}], "data", "config.yaml"))))
	if err != nil {
		t.Fatal(err)
	}
	// A large account number stays a number (Helm reads YAML numbers as floats).
	if u := cfg.UserByGitHubID(123456789); u == nil || u.ID != bob {
		t.Errorf("githubId 123456789: %+v", cfg.Users)
	}
	// The e2e users are ServiceAccounts: a Role in their namespace, on serviceaccounts, by name.
	objs = apiObjects(t)
	if r := objs[objKey{"Role", "angband-agents", "angband-api-impersonate"}]; r == nil {
		t.Error("no impersonation Role for the e2e users' ServiceAccounts")
	} else if n := strs(dig(r, "rules", 0, "resourceNames")); !slices.Equal(n, []string{"e2e-alice", "e2e-bob", "e2e-carol"}) || !slices.Equal(strs(dig(r, "rules", 0, "resources")), []string{"serviceaccounts"}) {
		t.Errorf("impersonation Role: %v", dig(r, "rules"))
	}
	if rules, _ := dig(objs[objKey{"ClusterRole", "", "angband-api-impersonate"}], "rules").([]any); len(rules) != 0 {
		t.Errorf("ServiceAccount users only, but the ClusterRole has %v", rules)
	}
}

func TestAPIRefused(t *testing.T) {
	u := func(gid string) string {
		return "users: [{id: " + alice + ", github: a, " + gid + "kube: {user: a}}]\n"
	}
	for name, c := range map[string]struct{ values, want string }{
		"no client id":            {"api: {github: {clientId: ''}}\n", "api.github.clientId"},
		"no host":                 {"api: {host: ''}\n", "api.host"},
		"a user without githubId": {u(""), "githubId is required"},
		"a githubId not a number": {u("githubId: alice, "), "want the account's number"},
		"a githubId twice":        {"users: [{id: " + alice + ", github: a, githubId: 7, kube: {user: a}}, {id: " + bob + ", github: b, githubId: 7, kube: {user: b}}]\n", "another user's"},
		"GitHub not a provider":   {"api: {github: {url: 'https://ghe.example.com'}}\n", "not one of providers"},
		"GitHub over plain HTTP":  {"api: {github: {apiUrl: 'http://api.github.com'}}\n", "want https://"},
		"GitHub on another port":  {"api: {github: {apiUrl: 'https://api.github.com:8443'}}\n", "want https://"},
	} {
		f := filepath.Join(t.TempDir(), "v.yaml")
		if err := os.WriteFile(f, []byte(c.values), 0o600); err != nil {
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
