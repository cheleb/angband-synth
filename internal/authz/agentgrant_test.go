package authz

import (
	"context"
	"crypto/x509"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

const catalogYAML = `
secrets:
  GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [github.com, api.github.com], surfaces: [authorization]}
  GITHUB_APP_RO:
    placeholder: ANGBAND_PH_GITHUB_APP_RO
    hosts: [github.com, api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "1", privateKey: K, repositories: [repo-a, repo-b], permissions: {contents: read}}
  GITHUB_APP_CHECK:
    placeholder: ANGBAND_PH_GITHUB_APP_CHECK
    hosts: [api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "1", privateKey: K, permissions: {metadata: read}, installation: true}
  GITHUB_APP_NOKEY:
    placeholder: ANGBAND_PH_GITHUB_APP_NOKEY
    hosts: [api.github.com]
    surfaces: [authorization]
    source: {type: github-app, clientId: Iv23liTESTCLIENT, installationId: "1", privateKey: MISSING}
`

// scopedCatalog parses the catalog with a GitHub App factory that counts distinct scopes (one source each).
func scopedCatalog(t *testing.T) (*Policy, *atomic.Int32, map[string]string) {
	t.Helper()
	var sources atomic.Int32
	byScope := map[string]string{}
	get := func(name string, cfg GitHubAppConfig, _ AppSigner) CredentialSource {
		k := strings.Join(cfg.Repositories, ",")
		if _, ok := byScope[k]; !ok {
			byScope[k] = "ghs_" + strings.ReplaceAll(k, ",", "_")
			sources.Add(1)
		}
		return &staticSource{v: byScope[k]}
	}
	keyPEM := pemOf(t, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(appKey(t)))
	src := Sources{GitHubApp: func(n string, cfg GitHubAppConfig, signer AppSigner) CredentialSource {
		return &GitHubAppFamily{Name: n, Cfg: cfg, Signer: signer, Get: get}
	}}
	p, err := ParseGrants([]byte(catalogYAML), func(n string) (string, error) {
		if n == "K" {
			return keyPEM, nil
		}
		return "ghp_REALPAT", nil
	}, src)
	if err != nil {
		t.Fatal(err)
	}
	return p, &sources, byScope
}

func grant(name string, secrets []string, hosts []string, scopes map[string]Scope) *AgentGrant {
	return &AgentGrant{Namespace: "angband-agents", Name: name, Generation: 1,
		Spec: AgentGrantSpec{Secrets: secrets, Hosts: hosts, Scopes: scopes}}
}

// T58: what makes a grant acceptable.
func TestCheckGrant(t *testing.T) {
	p, _, _ := scopedCatalog(t)
	for name, c := range map[string]struct {
		g      *AgentGrant
		ok     bool
		reason string
	}{
		"valid":                {grant("a", []string{"GITHUB_TOKEN"}, []string{"api.github.com"}, nil), true, ReasonValid},
		"no secrets":           {grant("a", nil, []string{"api.github.com"}, nil), true, ReasonValid},
		"unknown secret":       {grant("a", []string{"NOPE"}, []string{"x"}, nil), false, ReasonUnknownSecret},
		"scope within ceiling": {grant("a", []string{"GITHUB_APP_RO"}, []string{"x"}, map[string]Scope{"GITHUB_APP_RO": {[]string{"repo-b"}}}), true, ReasonValid},
		"scope outside":        {grant("a", []string{"GITHUB_APP_RO"}, []string{"x"}, map[string]Scope{"GITHUB_APP_RO": {[]string{"repo-c"}}}), false, ReasonScopeNotAllowed},
		"scope not granted":    {grant("a", []string{"GITHUB_TOKEN"}, []string{"x"}, map[string]Scope{"GITHUB_APP_RO": {[]string{"repo-a"}}}), false, ReasonScopeNotAllowed},
		"scope on a file":      {grant("a", []string{"GITHUB_TOKEN"}, []string{"x"}, map[string]Scope{"GITHUB_TOKEN": {[]string{"repo-a"}}}), false, ReasonScopeNotAllowed},
		"empty scope":          {grant("a", []string{"GITHUB_APP_RO"}, []string{"x"}, map[string]Scope{"GITHUB_APP_RO": {}}), false, ReasonScopeNotAllowed},
		// Decision 33 (step 13c): an App secret is scoped, unless the catalog marks it installation: true.
		"unscoped app secret":       {grant("a", []string{"GITHUB_APP_RO"}, []string{"x"}, nil), false, ReasonScopeRequired},
		"unscoped, other scoped":    {grant("a", []string{"GITHUB_APP_RO", "GITHUB_APP_CHECK"}, []string{"x"}, map[string]Scope{"GITHUB_APP_CHECK": {[]string{"repo-a"}}}), false, ReasonScopeRequired},
		"installation unscoped":     {grant("a", []string{"GITHUB_APP_CHECK"}, []string{"x"}, nil), true, ReasonValid},
		"installation scoped":       {grant("a", []string{"GITHUB_APP_CHECK"}, []string{"x"}, map[string]Scope{"GITHUB_APP_CHECK": {[]string{"repo-a"}}}), true, ReasonValid},
		"unavailable key, scoped":   {grant("a", []string{"GITHUB_APP_NOKEY"}, []string{"x"}, map[string]Scope{"GITHUB_APP_NOKEY": {[]string{"r"}}}), true, ReasonValid},
		"unavailable key, unscoped": {grant("a", []string{"GITHUB_APP_NOKEY"}, []string{"x"}, nil), false, ReasonScopeRequired},
	} {
		ok, reason, _ := CheckGrant(p, c.g)
		if ok != c.ok || reason != c.reason {
			t.Errorf("%s: got %v %s, want %v %s", name, ok, reason, c.ok, c.reason)
		}
	}
	if ok, _, _ := CheckGrant(nil, grant("a", nil, []string{"x"}, nil)); ok {
		t.Error("no catalog: not accepted")
	}
}

func TestAuthorizeGrant(t *testing.T) {
	p, _, _ := scopedCatalog(t)
	tok := map[string]string{"authorization": "token ANGBAND_PH_GITHUB_TOKEN"}
	now := time.Now()
	g := grant("a", []string{"GITHUB_TOKEN"}, []string{"api.github.com"}, nil)
	if d := Authorize(p, g, now, "a", "api.github.com", tok); !d.Allow || d.Set["authorization"] != "token ghp_REALPAT" {
		t.Fatalf("valid grant: %+v", d)
	}
	for name, c := range map[string]struct {
		g     *AgentGrant
		agent string
		want  string
	}{
		"unknown caller": {g, "", "unknown caller"},
		"no grant":       {nil, "a", "no grant for agent a"},
		"not accepted":   {grant("a", []string{"NOPE"}, []string{"api.github.com"}, nil), "a", "not accepted (UnknownSecret)"},
		"host":           {grant("a", []string{"GITHUB_TOKEN"}, []string{"github.com"}, nil), "a", "host api.github.com not allowed"},
	} {
		if d := Authorize(p, c.g, now, c.agent, "api.github.com", tok); d.Allow || !strings.Contains(d.Reason, c.want) {
			t.Errorf("%s: %+v", name, d)
		}
	}
	// Expiry: allowed until expiresAt, denied from then on.
	exp := now.Add(20 * time.Second)
	g.Spec.ExpiresAt = &exp
	if d := Authorize(p, g, now.Add(19*time.Second), "a", "api.github.com", tok); !d.Allow {
		t.Fatalf("before expiry: %+v", d)
	}
	if d := Authorize(p, g, exp, "a", "api.github.com", tok); d.Allow || !strings.Contains(d.Reason, "expired") {
		t.Fatalf("at expiry: %+v", d)
	}
}

// T58/T65 (unit): a scoped grant gets the token of its scope; the same scope shares a source; an unscoped one nothing.
func TestScopedTokens(t *testing.T) {
	p, sources, _ := scopedCatalog(t)
	ph := map[string]string{"authorization": "token ANGBAND_PH_GITHUB_APP_RO"}
	val := func(g *AgentGrant) string {
		d := Authorize(p, g, time.Now(), g.Name, "api.github.com", ph)
		if !d.Allow {
			t.Fatalf("%s: %+v", g.Name, d)
		}
		return strings.TrimPrefix(d.Set["authorization"], "token ")
	}
	sc := func(r ...string) map[string]Scope { return map[string]Scope{"GITHUB_APP_RO": {r}} }
	hosts := []string{"api.github.com"}
	a := val(grant("agent-a", []string{"GITHUB_APP_RO"}, hosts, sc("repo-a")))
	b := val(grant("agent-b", []string{"GITHUB_APP_RO"}, hosts, sc("repo-b")))
	a2 := val(grant("agent-a2", []string{"GITHUB_APP_RO"}, hosts, sc("repo-a")))
	ba := val(grant("agent-ba", []string{"GITHUB_APP_RO"}, hosts, sc("repo-b", "repo-a"))) // order-insensitive
	ab := val(grant("agent-ab", []string{"GITHUB_APP_RO"}, hosts, sc("repo-a", "repo-b")))
	if a != "ghs_repo-a" || b != "ghs_repo-b" || a2 != a || ba != ab {
		t.Fatalf("a=%s b=%s a2=%s ba=%s ab=%s", a, b, a2, ba, ab)
	}
	if sources.Load() != 3 { // repo-a, repo-b, repo-a+repo-b
		t.Fatalf("sources=%d, want 3", sources.Load())
	}
	// An unscoped grant no longer gets the ceiling (decision 33): it isn't accepted.
	if d := Authorize(p, grant("agent-c", []string{"GITHUB_APP_RO"}, hosts, nil), time.Now(), "agent-c", "api.github.com", ph); d.Allow || !strings.Contains(d.Reason, ReasonScopeRequired) {
		t.Fatalf("unscoped: %+v", d)
	}
}

func grantObject(name string, gen int64, secrets ...string) *unstructured.Unstructured {
	s := make([]any, len(secrets))
	for i, v := range secrets {
		s[i] = v
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
		"metadata": map[string]any{"name": name, "namespace": "angband-agents", "generation": gen},
		"spec":     map[string]any{"secrets": s, "hosts": []any{"api.github.com"}},
	}}
	return u
}

// T60 (unit): the Accepted condition follows CheckGrant, and is written only when it changes.
func TestStatusWriter(t *testing.T) {
	p, _, _ := scopedCatalog(t)
	scheme := runtime.NewScheme()
	gvk := schema.GroupVersionKind{Group: "angband.io", Version: "v1alpha1", Kind: "AgentGrant"}
	scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind("AgentGrantList"), &unstructured.UnstructuredList{})
	good, bad := grantObject("good", 1, "GITHUB_TOKEN"), grantObject("bad", 2, "NOPE")
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schema.GroupVersionResource]string{AgentGrantGVR: "AgentGrantList"}, good, bad)
	var writes atomic.Int32
	dyn.PrependReactor("update", "agentgrants", func(k8stesting.Action) (bool, runtime.Object, error) {
		writes.Add(1)
		return false, nil, nil
	})
	w := &StatusWriter{Dyn: dyn, Log: quiet(), Policy: func() *Policy { return p }, Now: time.Now}
	get := func(n string) *unstructured.Unstructured {
		u, err := dyn.Resource(AgentGrantGVR).Namespace("angband-agents").Get(context.Background(), n, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	w.Sync(good)
	w.Sync(bad)
	gc, bc := acceptedCondition(get("good")), acceptedCondition(get("bad"))
	if gc["status"] != "True" || gc["reason"] != ReasonValid || gc["observedGeneration"] != int64(1) {
		t.Fatalf("good: %v", gc)
	}
	if bc["status"] != "False" || bc["reason"] != ReasonUnknownSecret || !strings.Contains(bc["message"].(string), "NOPE") {
		t.Fatalf("bad: %v", bc)
	}
	n := writes.Load()
	w.Sync(get("good")) // unchanged: no write (no loop with the informer)
	w.Sync(get("bad"))
	if writes.Load() != n {
		t.Fatalf("unchanged status rewritten: %d → %d writes", n, writes.Load())
	}
}
