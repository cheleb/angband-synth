package cacheadmin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// apiServer stands in for the API server: it records the paths asked for and answers like angband-cache would
// through the service proxy, or refuses (403) when forbid is set.
func apiServer(t *testing.T, forbid bool) (*Client, *[]string) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		if forbid {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"services \"angband-cache:admin\" is forbidden"}`))
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/proxy/stats"):
			w.Write([]byte(`{"hosts":["repo1.maven.org"],"bytes":10,"maxBytes":100,"entries":1,"requests":{"hit":2}}`))
		case strings.HasSuffix(r.URL.Path, "/proxy/entries") && r.Method == http.MethodGet:
			w.Write([]byte(`{"entries":[{"key":"repo1.maven.org/maven2/x.jar","status":200,"size":10}],"truncated":false}`))
		case strings.HasSuffix(r.URL.Path, "/proxy/entries") && r.Method == http.MethodDelete:
			w.Write([]byte(`{"removed":1,"bytes":10}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	kc, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &Client{KC: kc, Namespace: "angband-egress"}, &seen
}

func TestClient(t *testing.T) {
	c, seen := apiServer(t, false)
	ctx := context.Background()
	if s, err := c.Stats(ctx); err != nil || s.Entries != 1 || s.Hosts[0] != "repo1.maven.org" || s.Requests["hit"] != 2 {
		t.Fatalf("%+v %v", s, err)
	}
	if l, err := c.List(ctx, "repo1.maven.org/maven2/", 5); err != nil || len(l.Entries) != 1 {
		t.Fatalf("%+v %v", l, err)
	}
	if d, err := c.Delete(ctx, "repo1.maven.org/maven2/", false); err != nil || d.Removed != 1 {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := c.Delete(ctx, "", false); err == nil {
		t.Error("an empty prefix without all: accepted")
	}
	if _, err := c.Delete(ctx, "", true); err != nil {
		t.Error(err)
	}
	// The admin port, named as RBAC sees it (the Role angband-cache-admin lists this form).
	want := []string{
		"GET /api/v1/namespaces/angband-egress/services/angband-cache:admin/proxy/stats?",
		"GET /api/v1/namespaces/angband-egress/services/angband-cache:admin/proxy/entries?limit=5&prefix=repo1.maven.org%2Fmaven2%2F",
		"DELETE /api/v1/namespaces/angband-egress/services/angband-cache:admin/proxy/entries?prefix=repo1.maven.org%2Fmaven2%2F",
		"DELETE /api/v1/namespaces/angband-egress/services/angband-cache:admin/proxy/entries?all=true&prefix=",
	}
	if strings.Join(*seen, "\n") != strings.Join(want, "\n") {
		t.Errorf("asked:\n%s\nwant:\n%s", strings.Join(*seen, "\n"), strings.Join(want, "\n"))
	}
}

func TestForbiddenSaysWhichRole(t *testing.T) {
	c, _ := apiServer(t, true)
	if _, err := c.Stats(context.Background()); err == nil || !strings.Contains(err.Error(), "angband-cache-admin") {
		t.Errorf("%v", err)
	}
}

func TestCheckPrefix(t *testing.T) {
	hosts := []string{"repo.scala-sbt.org", "repo1.maven.org"}
	for p, ok := range map[string]bool{
		"":                              true,
		"repo1.maven.org/":              true,
		"repo1.maven.org/maven2/org/":   true,
		"repo1":                         true, // part of a host name
		"repo":                          true,
		"repo1.maven.org":               true,
		"mirror.corp.example/maven2/":   false, // an external manager's host, say
		"repo.maven.apache.org/maven2/": false,
		"repo1.maven.org.evil/x":        false,
		"github.com":                    false,
	} {
		err := CheckPrefix(p, hosts)
		if (err == nil) != ok {
			t.Errorf("%q: %v", p, err)
		}
		if err != nil && !strings.Contains(err.Error(), "external repository manager") {
			t.Errorf("%q: %v", p, err)
		}
	}
	if err := CheckPrefix("anything/", nil); err != nil {
		t.Errorf("an older angband-cache (no hosts): %v", err)
	}
}
