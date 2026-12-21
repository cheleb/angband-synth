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
)

// Step 14b: how a grant names a repository.
func TestScopeName(t *testing.T) {
	var none *Installations
	objects := &Installations{Objects: []string{"org-b"}}
	catalog := &Installations{Catalog: []string{"org-a"}, Objects: []string{"org-b"}}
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
	} {
		if got := c.in.ScopeName(c.owner, "x"); got != c.want {
			t.Errorf("%+v %s: %s, want %s", c.in, c.owner, got, c.want)
		}
		if err := c.in.NotInstalled(c.owner); (err != nil) != c.refused || (err != nil && !strings.Contains(err.Error(), "isn't installed on "+c.owner)) {
			t.Errorf("%+v %s: %v", c.in, c.owner, err)
		}
	}
}

func TestCatalogOwners(t *testing.T) {
	got, err := CatalogOwners(`secrets:
  A: {source: {type: github-app, owner: Org-A}}
  B: {source: {type: github-app, owner: org-a}}
  C: {source: {type: github-app}}
  D: {source: {type: static, owner: nope}}
  E: {source: {type: github-app, owner: Zed}}
`)
	if err != nil || !slices.Equal(got, []string{"org-a", "zed"}) {
		t.Errorf("%v %v", got, err)
	}
	if _, err := CatalogOwners("secrets: ["); err == nil {
		t.Error("a broken catalog read")
	}
	if got := ObjectOwners([]string{"b", "A", "a"}); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("objects %v", got)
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
