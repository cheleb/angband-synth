package chart

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The web UI (plans/phase-8-api-and-web.md, step 8d): off unless asked for; when on, it has no right in Kubernetes,
// reaches angband-api and its database and nothing else, and only it reaches the database.

const webNS = "angband-web"

func webEnv(objs map[objKey]map[string]any) map[string]any {
	env := map[string]any{}
	for _, e := range list2(dig(objs[objKey{"Deployment", webNS, "angband-web"}], "spec", "template", "spec", "containers", 0, "env")) {
		env[str(dig(e, "name"))] = e
	}
	return env
}

func TestWebOffByDefault(t *testing.T) {
	for k := range apiObjects(t, "--set", "web.enabled=false") {
		if k.ns == webNS || strings.HasPrefix(k.name, "angband-web") {
			t.Errorf("%v rendered with the web UI off", k)
		}
	}
}

func TestWebOn(t *testing.T) {
	objs := apiObjects(t)
	for _, k := range []objKey{
		{"Namespace", "", webNS}, {"ServiceAccount", webNS, "angband-web"}, {"Deployment", webNS, "angband-web"}, {"Service", webNS, "angband-web"},
		{"PersistentVolumeClaim", webNS, "angband-web-db"}, {"Deployment", webNS, "angband-web-db"}, {"Service", webNS, "angband-web-db"},
		{"SecretStore", webNS, "angband-store"}, {"ExternalSecret", webNS, "angband-web-db"},
		{"NetworkPolicy", webNS, "default-deny-all"}, {"NetworkPolicy", webNS, "angband-web"}, {"NetworkPolicy", webNS, "angband-web-db"},
		{"VirtualService", "angband-ingress", "angband-web"}, {"Certificate", "angband-ingress", "angband-web-tls"},
	} {
		if objs[k] == nil {
			t.Errorf("missing %v", k)
		}
	}
	l := dig(objs[objKey{"Namespace", "", webNS}], "metadata", "labels")
	if dig(l, "pod-security.kubernetes.io/enforce") != "restricted" || dig(l, "istio-injection") != "disabled" || dig(l, "angband.io/store-ca") != "true" || dig(l, "angband.io/agents") != nil {
		t.Errorf("the namespace's labels: %v", l)
	}

	// No right of its own: no token in its pods, and no binding names its namespace.
	for _, d := range []string{"angband-web", "angband-web-db"} {
		dep := objs[objKey{"Deployment", webNS, d}]
		if dig(dep, "spec", "template", "spec", "automountServiceAccountToken") != false {
			t.Errorf("%s: a Kubernetes token in its pod", d)
		}
		// One pod at a time: the sessions are in memory, the volume is one pod's.
		if dig(dep, "spec", "replicas") != float64(1) || dig(dep, "spec", "strategy", "type") != "Recreate" {
			t.Errorf("%s: %v replicas, %v", d, dig(dep, "spec", "replicas"), dig(dep, "spec", "strategy"))
		}
	}
	for k, o := range objs {
		for _, s := range list2(dig(o, "subjects")) {
			if dig(s, "namespace") == webNS {
				t.Errorf("%v binds %v", k, s)
			}
		}
	}

	// Where it is, for GitHub, for the API and for the browser: the same host.
	env := webEnv(objs)
	if v := str(dig(env["SERVER_ORIGIN"], "value")); v != "https://web.angband-e2e.test" {
		t.Errorf("SERVER_ORIGIN = %q", v)
	}
	if v := str(dig(env["ANGBAND_API_URL"], "value")); v != "http://angband-api.angband-api.svc.cluster.local:8080" {
		t.Errorf("ANGBAND_API_URL = %q", v)
	}
	if v := str(dig(env["DATABASE_JDBC_URL"], "value")); v != "jdbc:postgresql://angband-web-db.angband-web.svc.cluster.local:5432/angband_web" {
		t.Errorf("DATABASE_JDBC_URL = %q", v)
	}
	// The password: from the store, at the web UI's own path, with its own role; the same Secret for both pods.
	if e := env["DATABASE_PASSWORD"]; dig(e, "value") != nil || dig(e, "valueFrom", "secretKeyRef", "name") != "angband-web-db" {
		t.Errorf("DATABASE_PASSWORD: %v", e)
	}
	if k := dig(objs[objKey{"ExternalSecret", webNS, "angband-web-db"}], "spec", "data", 0, "remoteRef", "key"); k != "e2e/web/DATABASE_PASSWORD" {
		t.Errorf("the password's path: %v", k)
	}
	if r := dig(objs[objKey{"SecretStore", webNS, "angband-store"}], "spec", "provider", "vault", "auth", "kubernetes", "role"); r != "angband-e2e-web" {
		t.Errorf("the store's role: %v", r)
	}

	// The ingress: a host and a certificate each.
	servers := list2(dig(objs[objKey{"Gateway", "angband-ingress", "angband-ingress"}], "spec", "servers"))
	if len(servers) != 2 || !slices.Equal(strs(dig(servers[1], "hosts")), []string{"web.angband-e2e.test"}) || dig(servers[1], "tls", "credentialName") != "angband-web-tls" ||
		!slices.Equal(strs(dig(servers[0], "hosts")), []string{"api.angband-e2e.test"}) || dig(servers[0], "tls", "credentialName") != "angband-api-tls" {
		t.Errorf("the gateway's servers: %v", servers)
	}
	vs := objs[objKey{"VirtualService", "angband-ingress", "angband-web"}]
	if !slices.Equal(strs(dig(vs, "spec", "hosts")), []string{"web.angband-e2e.test"}) || dig(vs, "spec", "http", 0, "route", 0, "destination", "host") != "angband-web.angband-web.svc.cluster.local" {
		t.Errorf("its route: %v", dig(vs, "spec"))
	}
}

// peers are a NetworkPolicy's, one per line: the namespace ("" for its own), the pods, the ports.
func peers(np map[string]any, direction, side string) []string {
	var out []string
	for _, r := range list2(dig(np, "spec", direction)) {
		var ports []string
		for _, p := range list2(dig(r, "ports")) {
			ports = append(ports, fmt.Sprint(dig(p, "protocol"), " ", dig(p, "port")))
		}
		for _, p := range list2(dig(r, side)) {
			who := str(dig(p, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name")) + "/" +
				str(dig(p, "podSelector", "matchLabels", "app")) + str(dig(p, "podSelector", "matchLabels", "istio")) + str(dig(p, "podSelector", "matchLabels", "k8s-app"))
			if c := str(dig(p, "ipBlock", "cidr")); c != "" {
				who = c
			}
			out = append(out, who+" "+strings.Join(ports, ","))
		}
		if len(list2(dig(r, side))) == 0 {
			out = append(out, "anyone "+strings.Join(ports, ","))
		}
	}
	return out
}

func TestWebNetwork(t *testing.T) {
	objs := apiObjects(t)
	np := func(ns, name string) map[string]any { return objs[objKey{"NetworkPolicy", ns, name}] }
	for _, c := range []struct {
		what            string
		np              map[string]any
		direction, side string
		want            []string
	}{
		{"into the web UI", np(webNS, "angband-web"), "ingress", "from", []string{"angband-ingress/angband-ingress TCP 8080"}},
		{"out of the web UI", np(webNS, "angband-web"), "egress", "to", []string{"kube-system/kube-dns UDP 53,TCP 53", "angband-api/angband-api TCP 8080", "/angband-web-db TCP 5432"}},
		{"into the database", np(webNS, "angband-web-db"), "ingress", "from", []string{"/angband-web TCP 5432"}},
		{"out of the database", np(webNS, "angband-web-db"), "egress", "to", nil},
		{"into angband-api", np("angband-api", "angband-api"), "ingress", "from", []string{"angband-ingress/angband-ingress TCP 8080", "angband-web/angband-web TCP 8080"}},
	} {
		if got := peers(c.np, c.direction, c.side); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
		if !slices.Equal(strs(dig(c.np, "spec", "policyTypes")), []string{"Ingress", "Egress"}) {
			t.Errorf("%s: the policy isn't for both directions", c.what)
		}
	}
	if got := peers(np("angband-ingress", "gateway"), "egress", "to"); !slices.Contains(got, "angband-web/angband-web TCP 8080") {
		t.Errorf("out of the ingress gateway: %q", got)
	}
	// Without the web UI, the ingress gateway alone reaches the API.
	objs = apiObjects(t, "--set", "web.enabled=false")
	if got := peers(np("angband-api", "angband-api"), "ingress", "from"); !slices.Equal(got, []string{"angband-ingress/angband-ingress TCP 8080"}) {
		t.Errorf("into angband-api, the web UI off: %q", got)
	}
}

// A database elsewhere: none of the chart's, and the way to that one only.
func TestWebExternalDatabase(t *testing.T) {
	const url = "jdbc:postgresql://db.example.com/web?sslmode=verify-full"
	objs := apiObjects(t, "--set", "web.database.external.url="+url, "--set", "web.database.external.cidrs={192.0.2.0/24}")
	for _, k := range []objKey{{"Deployment", webNS, "angband-web-db"}, {"Service", webNS, "angband-web-db"}, {"PersistentVolumeClaim", webNS, "angband-web-db"}, {"NetworkPolicy", webNS, "angband-web-db"}} {
		if objs[k] != nil {
			t.Errorf("%v rendered, with a database elsewhere", k)
		}
	}
	if v := dig(webEnv(objs)["DATABASE_JDBC_URL"], "value"); v != url {
		t.Errorf("DATABASE_JDBC_URL = %v", v)
	}
	if objs[objKey{"ExternalSecret", webNS, "angband-web-db"}] == nil {
		t.Error("no password")
	}
	want := []string{"kube-system/kube-dns UDP 53,TCP 53", "angband-api/angband-api TCP 8080", "192.0.2.0/24 TCP 5432"}
	if got := peers(objs[objKey{"NetworkPolicy", webNS, "angband-web"}], "egress", "to"); !slices.Equal(got, want) {
		t.Errorf("out of the web UI: %q, want %q", got, want)
	}
}

func TestWebRefused(t *testing.T) {
	for name, c := range map[string]struct {
		set  []string
		want string
	}{
		"no API":                          {[]string{"api.enabled=false"}, "needs angband-api"},
		"no host":                         {[]string{"web.host="}, "web.host"},
		"the API's host":                  {[]string{"web.host=api.angband-e2e.test"}, "a name of its own"},
		"GitHub sends browsers elsewhere": {[]string{"web.host=other.test"}, "want https://other.test/login/callback"},
		"no login with a browser":         {[]string{"api.webLogin.callbackUrl="}, "want https://web.angband-e2e.test/login/callback"},
		"a path for a key":                {[]string{"web.database.passwordKey=../api/X"}, "is not a key"},
		"a password in the address":       {[]string{"web.database.external.url=jdbc:postgresql://db/web?password=x", "web.database.external.cidrs={192.0.2.1/32}"}, "without the password"},
		"a database somewhere":            {[]string{"web.database.external.url=jdbc:postgresql://db/web"}, "web.database.external.cidrs"},
		"not a PostgreSQL":                {[]string{"web.database.external.url=jdbc:mysql://db/web", "web.database.external.cidrs={192.0.2.1/32}"}, "want jdbc:postgresql://"},
	} {
		args := []string{"template", "angband", "../../deploy/charts/angband", "-f", e2eValues, "--set", "cluster.apiServer.ip=10.0.0.1"}
		for _, s := range c.set {
			args = append(args, "--set", s)
		}
		if out, err := exec.Command("helm", args...).CombinedOutput(); err == nil || !strings.Contains(string(out), c.want) {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}
