package agent

import (
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kfake "k8s.io/client-go/kubernetes/fake"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Step 14b: how a grant names a repository.
func TestScopeName(t *testing.T) {
	var none *Installations
	objects := &Installations{Objects: []string{"org-b"}}
	catalog := &Installations{Catalog: []string{"org-a"}, Objects: []string{"org-b"}}
	template := &Installations{Template: true, Objects: []string{"org-b"}}
	for _, c := range []struct {
		in          *Installations
		owner, want string
		refused     bool
	}{
		{none, "Org-A", "x", false},             // before 14b: short names
		{&Installations{}, "org-a", "x", false}, // a catalog that names no owner: nothing changes
		{objects, "Org-B", "Org-B/x", false},    // an object names it (case ignored), spelled as given
		{objects, "org-a", "x", false},          // the catalog's, unnamed: short
		{catalog, "ORG-A", "ORG-A/x", false},
		{catalog, "org-b", "org-b/x", false},
		{catalog, "org-c", "org-c/x", true}, // a short name would be org-a's x
		// Step 17: no installation of its own, every name full, an owner no object names not installed.
		{template, "Org-B", "Org-B/x", false},
		{template, "org-a", "org-a/x", true},
		{&Installations{Template: true}, "org-a", "org-a/x", true},
	} {
		if got := c.in.ScopeName(c.owner, "x"); got != c.want {
			t.Errorf("%+v %s: %s, want %s", c.in, c.owner, got, c.want)
		}
		if err := c.in.NotInstalled(c.owner); (err != nil) != c.refused || (err != nil && !strings.Contains(err.Error(), "isn't installed on "+c.owner)) {
			t.Errorf("%+v %s: %v", c.in, c.owner, err)
		}
	}
}

func TestReadCatalog(t *testing.T) {
	got, err := ReadCatalog(`secrets:
  A: {source: {type: github-app, owner: Org-A, clientId: c, installationId: "1", privateKey: K}}
  B: {source: {type: github-app, owner: org-a}}
  C: {source: {type: github-app, clientId: c, installationId: "1", privateKey: K}}
  D: {source: {type: static, owner: nope}}
  E: {source: {type: github-app, owner: Zed}}
  W: {source: {type: anthropic-wif, federationRuleId: r, organizationId: o}}
`)
	if err != nil || !slices.Equal(got.Catalog, []string{"org-a", "zed"}) || got.Template || got.LinkedOnly {
		t.Errorf("%+v %v", got, err)
	}
	// Step 17: no installation, no IDs of its own.
	got, err = ReadCatalog(`secrets:
  GH: {source: {type: github-app, permissions: {contents: read}}}
  GS: {source: {type: github-app, signer: {transit: {key: k}}, clientId: c, installationId: "1"}}
  W: {source: {type: anthropic-wif, tokenUrl: "https://api.anthropic.com/v1/oauth/token"}}
`)
	if err != nil || len(got.Catalog) != 0 || !got.Template || !got.LinkedOnly {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := ReadCatalog("secrets: ["); err == nil {
		t.Error("a broken catalog read")
	}
}

// Step 14c: which installation answers for an owner, and who is refused (decision 8).
func TestInstallationsAccepted(t *testing.T) {
	obj := func(name string, gen int64, c *metav1.Condition) v1alpha1.GitHubInstallation {
		o := v1alpha1.GitHubInstallation{ObjectMeta: metav1.ObjectMeta{Name: name, Generation: gen}}
		if c != nil {
			o.Status.Conditions = []metav1.Condition{*c}
		}
		return o
	}
	cond := func(st metav1.ConditionStatus, reason string, gen int64) *metav1.Condition {
		return &metav1.Condition{Type: "Accepted", Status: st, Reason: reason, Message: "m", ObservedGeneration: gen}
	}
	in := &Installations{Catalog: []string{"org-a"}}
	in.AddObjects([]v1alpha1.GitHubInstallation{
		obj("org-b", 1, cond(metav1.ConditionTrue, "Valid", 1)),
		obj("org-c", 1, cond(metav1.ConditionFalse, "WrongAccount", 1)),
		obj("org-d", 2, cond(metav1.ConditionTrue, "Valid", 1)), // an older generation's answer
		obj("org-e", 1, nil),
	})
	if !slices.Equal(in.Objects, []string{"org-b", "org-c", "org-d", "org-e"}) {
		t.Errorf("objects %v", in.Objects)
	}
	for owner, c := range map[string]struct{ via, refused string }{
		"org-a": {"", ""},
		"Org-B": {"Org-B", ""},
		"org-c": {"", "isn't accepted (WrongAccount: m)"},
		"org-d": {"", "isn't accepted (not checked yet)"},
		"org-e": {"", "isn't accepted (not checked yet)"},
		"org-z": {"", "Angband isn't installed on org-z"},
	} {
		if got := in.Via(owner); got != c.via {
			t.Errorf("%s: via %q, want %q", owner, got, c.via)
		}
		err := in.NotInstalled(owner)
		if (err == nil) != (c.refused == "") || (err != nil && !strings.Contains(err.Error(), c.refused)) {
			t.Errorf("%s: %v, want %q", owner, err, c.refused)
		}
		if r, ok := RefusalOf(err); err != nil && (!ok || r.Kind != NotInstalled) {
			t.Errorf("%s: %v isn't a NotInstalled refusal", owner, err)
		}
	}
	// No catalog owner: an owner nothing names is the catalog's, still; a refused object, still refused.
	none := &Installations{}
	none.AddObjects([]v1alpha1.GitHubInstallation{obj("org-c", 1, cond(metav1.ConditionFalse, "NotFound", 1))})
	if none.NotInstalled("org-z") != nil || none.NotInstalled("org-c") == nil {
		t.Errorf("without a catalog owner: %v, %v", none.NotInstalled("org-z"), none.NotInstalled("org-c"))
	}
	if got := OwnerPlaceholder("ANGBAND_PH_X", "my-org"); got != "ANGBAND_PH_X__MY_ORG" {
		t.Errorf("placeholder %s", got)
	}
	if got := OwnerPlaceholder("ANGBAND_PH_X", ""); got != "ANGBAND_PH_X" {
		t.Errorf("no owner: %s", got)
	}
}

func TestGrantFullName(t *testing.T) {
	s := spec()
	s.Scoped = s.Owner + "/" + s.Repo
	g, err := Grant(mustConfig(t, testConfig), s)
	if err != nil {
		t.Fatal(err)
	}
	if r := g.Spec.Scopes["GITHUB_APP_RW"].Repositories; !slices.Equal(r, []string{s.Scoped}) {
		t.Errorf("scope %v, want %s", r, s.Scoped)
	}
}

// A grant from before step 14b, with the short name, gets the full one when it's extended; never a scope on another
// repository, and nothing without Installations.
func TestExtendRenamesTheScope(t *testing.T) {
	old := func() *unstructured.Unstructured {
		g := grantObject("a", nil)
		g.Object["spec"].(map[string]any)["scopes"] = map[string]any{
			"GITHUB_APP_RW": map[string]any{"repositories": []any{"x"}},
			"OTHER":         map[string]any{"repositories": []any{"y"}},
		}
		return g
	}
	set := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: StatefulSetName("a"), Namespace: "ns",
		Annotations: map[string]string{AnnotationRepo: "org-a/x"}}}
	scopes := func(c *Client) map[string]any {
		if _, err := c.Extend(t.Context(), "a", time.Hour); err != nil {
			t.Fatal(err)
		}
		g, err := c.Dyn.Resource(GrantGVR).Namespace("ns").Get(t.Context(), "a", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		s, _, _ := unstructured.NestedMap(g.Object, "spec", "scopes")
		return s
	}
	repos := func(s map[string]any, k string) []string {
		r, _, _ := unstructured.NestedStringSlice(s, k, "repositories")
		return r
	}
	s := scopes(&Client{KC: kfake.NewClientset(set), Dyn: fakeGrants(old()), Namespace: "ns"})
	if !slices.Equal(repos(s, "GITHUB_APP_RW"), []string{"x"}) {
		t.Errorf("without Installations: %v", s)
	}
	s = scopes(&Client{KC: kfake.NewClientset(set), Dyn: fakeGrants(old()), Namespace: "ns",
		Installations: &Installations{Catalog: []string{"org-a"}}})
	if !slices.Equal(repos(s, "GITHUB_APP_RW"), []string{"org-a/x"}) || !slices.Equal(repos(s, "OTHER"), []string{"y"}) {
		t.Errorf("with the catalog's owner: %v", s)
	}
	// An owner no installation names is refused, the grant left as it is.
	_, err := (&Client{KC: kfake.NewClientset(set), Dyn: fakeGrants(old()), Namespace: "ns",
		Installations: &Installations{Catalog: []string{"org-z"}}}).Extend(t.Context(), "a", time.Hour)
	if err == nil || !strings.Contains(err.Error(), "isn't installed on org-a") {
		t.Errorf("err %v", err)
	}
}

// Where a repository's organization's Claude access comes from, as angband-authz decides it (step 16c, decision 8).
func TestNoAnthropic(t *testing.T) {
	accepted := []metav1.Condition{{Type: "Accepted", Status: metav1.ConditionTrue, ObservedGeneration: 1}}
	in := &Installations{Catalog: []string{"org-a"}}
	in.AddObjects([]v1alpha1.GitHubInstallation{
		{ObjectMeta: metav1.ObjectMeta{Name: "org-b", Generation: 1}, Spec: v1alpha1.GitHubInstallationSpec{Owner: "org-b", Anthropic: "acme"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "org-c", Generation: 1}, Spec: v1alpha1.GitHubInstallationSpec{Owner: "org-c"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "org-d", Generation: 1}, Spec: v1alpha1.GitHubInstallationSpec{Owner: "org-d", Anthropic: "gone"}},
	})
	in.AddAnthropic([]v1alpha1.AnthropicOrganization{
		{ObjectMeta: metav1.ObjectMeta{Name: "acme", Generation: 1}, Status: v1alpha1.AnthropicOrganizationStatus{Conditions: accepted}},
		{ObjectMeta: metav1.ObjectMeta{Name: "stale", Generation: 2}, Status: v1alpha1.AnthropicOrganizationStatus{Conditions: accepted}},
	})
	for owner, want := range map[string]string{
		"Org-A": "", "org-b": "", "org-c": "linked to no Anthropic organization", "org-d": "gone, which isn't ready",
		"org-e": "isn't installed on org-e",
	} {
		if got := in.NoAnthropic(owner); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", owner, got, want)
		}
	}
	if got := (&Installations{}).NoAnthropic("anyone"); got != "" {
		t.Errorf("a catalog naming no owner: %q", got)
	}
	// Step 17: no fallback without the catalog's installation, or without its Anthropic organization.
	for _, c := range []struct {
		in          *Installations
		owner, want string
	}{
		{&Installations{Template: true}, "anyone", "isn't installed on anyone"},
		{&Installations{LinkedOnly: true}, "anyone", "isn't installed on anyone"},
		{&Installations{Catalog: []string{"org-a"}, LinkedOnly: true}, "org-a", "the catalog's own installation"},
	} {
		if got := c.in.NoAnthropic(c.owner); !strings.Contains(got, c.want) || got == "" {
			t.Errorf("%+v %s: %q, want %q", c.in, c.owner, got, c.want)
		}
	}
	in.LinkedOnly = true
	if got := in.NoAnthropic("org-b"); got != "" {
		t.Errorf("a linked organization, LinkedOnly: %q", got)
	}
	if got := (*Installations)(nil).NoAnthropic("anyone"); got != "" {
		t.Errorf("no catalog: %q", got)
	}
}
