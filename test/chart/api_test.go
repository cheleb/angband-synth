package chart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/internal/api"
	"github.com/cheleb/angband-synth/internal/users"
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
		{"ClusterRole", "", "angband-api"}, {"ClusterRoleBinding", "", "angband-api-users"}, {"Role", "angband-egress", "angband-api"},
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
	// The configuration is one the API accepts (the users aren't in it: they're User objects).
	cfg, err := api.ParseConfig([]byte(str(dig(objs[objKey{"ConfigMap", "angband-api", "angband-api"}], "data", "config.yaml"))))
	if err != nil {
		t.Fatalf("the API refuses the chart's configuration: %v", err)
	}
	if cfg.GitHub.ClientID == "" || len(cfg.PersonalSecrets) != 1 {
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

// Impersonation (decision 9): the API is bound to one ClusterRole for it, which the chart doesn't write: angband-users
// does, of the active users only, held to their names by an admission policy (the e2e tests try it). Nothing the chart
// renders impersonates anyone.
func TestAPIImpersonation(t *testing.T) {
	objs := apiObjects(t, "-f", usersValues(t))
	for k, o := range objs {
		if k.kind != "ClusterRole" && k.kind != "Role" {
			continue
		}
		for _, r := range list2(dig(o, "rules")) {
			if v := strs(dig(r, "verbs")); slices.Contains(v, "impersonate") || slices.Contains(v, "*") {
				t.Errorf("%v: %v", k, r)
			}
			if slices.Contains(strs(dig(r, "verbs")), "escalate") && (k.name != "angband-users" || !slices.Equal(strs(dig(r, "resourceNames")), []string{"angband-api-users"})) {
				t.Errorf("%v may escalate %v", k, dig(r, "resourceNames"))
			}
		}
	}
	b := objs[objKey{"ClusterRoleBinding", "", "angband-api-users"}]
	if objs[objKey{"ClusterRole", "", "angband-api-users"}] != nil || dig(b, "roleRef", "name") != "angband-api-users" ||
		dig(b, "subjects", 0, "name") != "angband-api" || dig(b, "subjects", 0, "namespace") != "angband-api" || dig(b, "subjects", 1) != nil {
		t.Errorf("the binding %v; the ClusterRole is angband-users' to write", b)
	}
	cfg, err := users.ParseConfig([]byte(str(dig(objs[objKey{"ConfigMap", "angband-egress", "angband-users"}], "data", "config.yaml"))))
	if err != nil || cfg.API == nil || cfg.API.ClusterRole != "angband-api-users" {
		t.Errorf("angband-users' configuration: %+v %v", cfg, err)
	}
	if objs[objKey{"ValidatingAdmissionPolicy", "", "angband-users-impersonation"}] == nil || objs[objKey{"ValidatingAdmissionPolicyBinding", "", "angband-users-impersonation"}] == nil {
		t.Error("no admission policy on the impersonation list")
	}
	// Without the API: no list, no right to write one.
	off := apiObjects(t, "--set", "api.enabled=false")
	if strings.Contains(fmt.Sprint(off[objKey{"ClusterRole", "", "angband-users"}]), "escalate") || off[objKey{"ValidatingAdmissionPolicy", "", "angband-users-impersonation"}] != nil {
		t.Error("the API off, but angband-users may write its list")
	}
}

func list2(v any) []any { l, _ := v.([]any); return l }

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

// Signing up (decision 21): off, the API may create no User; on, it may, and may never update one; only the admins
// listed may change them. What each may write is the admission policy's (the e2e tests try it).
func TestAPISignup(t *testing.T) {
	const dave = "da4e0000-0000-4000-8000-00000000000d"
	verbs := func(o map[string]any) []string {
		var out []string
		for _, r := range list2(dig(o, "rules")) {
			if slices.Contains(strs(dig(r, "resources")), "users") && slices.Contains(strs(dig(r, "apiGroups")), "angband.io") {
				out = append(out, strs(dig(r, "verbs"))...)
			}
		}
		return out
	}
	own, admins := objKey{"ClusterRole", "", "angband-api"}, objKey{"ClusterRoleBinding", "", "angband-api-admins"}
	on := apiObjects(t, "--set", "api.admins={"+alice+","+dave+"}", "--set", "api.signup.maxPending=7")
	if v := verbs(on[own]); !slices.Equal(v, []string{"get", "list", "watch", "create"}) {
		t.Errorf("sign-ups on, the API's rights on Users: %v", v)
	}
	if v := verbs(on[objKey{"ClusterRole", "", "angband-api-admins"}]); !slices.Equal(v, []string{"get", "list", "patch", "delete"}) {
		t.Errorf("the admins' rights: %v", v)
	}
	b := on[admins]
	if dig(b, "subjects", 0, "name") != "angband:user:"+alice || dig(b, "subjects", 1, "name") != "angband:user:"+dave || dig(b, "subjects", 2) != nil {
		t.Errorf("the admins: %v", dig(b, "subjects"))
	}
	cfg, err := api.ParseConfig([]byte(str(dig(on[objKey{"ConfigMap", "angband-api", "angband-api"}], "data", "config.yaml"))))
	if err != nil || !cfg.Signup.Enabled || cfg.Signup.MaxPending != 7 {
		t.Errorf("configuration: %+v %v", cfg, err)
	}
	off := apiObjects(t, "--set", "api.signup.enabled=false", "--set", "api.admins=null")
	if v := verbs(off[own]); !slices.Equal(v, []string{"get", "list", "watch"}) || off[admins] != nil {
		t.Errorf("sign-ups off, no admin: %v, %v", v, off[admins])
	}
	for _, o := range []map[objKey]map[string]any{on, off} { // whoever may change a User, the policy holds them
		if o[objKey{"ValidatingAdmissionPolicy", "", "angband-api-signup"}] == nil || o[objKey{"ValidatingAdmissionPolicyBinding", "", "angband-api-signup"}] == nil {
			t.Error("no admission policy on the Users")
		}
	}
	if out, err := exec.Command("helm", "template", "angband", "../../deploy/charts/angband", "-f", e2eValues,
		"--set", "cluster.apiServer.ip=10.0.0.1", "--set", "api.admins={alice}").CombinedOutput(); err == nil || !strings.Contains(string(out), "is not a user's id") {
		t.Errorf("an admin by handle: %v %s", err, out)
	}
}
