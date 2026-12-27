package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Step 14c: angband-api asks GitHub through the repository's owner's installation (an accepted GitHubInstallation's
// own placeholder, or the catalog's plain one), and refuses an owner with no accepted installation before asking.
// The catalog names Org; org-b's installation is accepted, org-c's isn't; nothing names org-d.
func TestOrganizationsOnGitHub(t *testing.T) {
	ctx := context.Background()
	admin := startKube(t)
	kc := must[*kubernetes.Clientset](t)(kubernetes.NewForConfig(admin))
	dyn := must[*dynamic.DynamicClient](t)(dynamic.NewForConfig(admin))
	seed(t, ctx, kc, dyn)
	catalog := strings.Replace(testCatalog, `installationId: "1", privateKey: K, permissions: {contents: write`, `installationId: "1", owner: Org, privateKey: K, permissions: {contents: write`, 1)
	must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "catalog"},
		Data: map[string]string{"grants.yaml": catalog}}, metav1.CreateOptions{}))
	installation := func(owner, status, reason string) {
		res := dyn.Resource(v1alpha1.GitHubInstallationResource)
		o := must[*unstructured.Unstructured](t)(res.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation", "metadata": map[string]any{"name": owner},
			"spec": map[string]any{"owner": owner, "clientId": "Iv1.x", "installationId": "7", "signer": map[string]any{"transit": map[string]any{"key": "k"}}},
		}}, metav1.CreateOptions{}))
		o.Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Accepted", "status": status, "reason": reason,
			"message": "said so", "observedGeneration": o.GetGeneration(), "lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}}}
		must[*unstructured.Unstructured](t)(res.UpdateStatus(ctx, o, metav1.UpdateOptions{}))
	}
	installation("org-b", "True", "Valid")
	installation("org-c", "False", "WrongAccount")
	s, hs := testServer(t, newFakeGitHub(t), admin)
	s.Own, s.OwnDyn = kc, dyn
	s.Catalog = &Catalog{Namespace: "default", Name: "catalog"}
	gh := &appGitHub{repos: []string{"Org/rw", "org-b/rw", "org-c/rw", "org-d/rw"}}
	s.Repositories = &Repositories{GitHub: gh}
	alice, _ := s.Tokens.Issue(aliceID, time.Hour)
	organizations := func(id string, orgs ...string) {
		u, _ := s.Users.ByID(id)
		u.Organizations = orgs
		s.Users.Set(u)
	}
	organizations(aliceID, "org", "org-b", "org-c", "org-d")
	up := func(repo string) (int, string) {
		gh.vias = nil
		st, _, b := do(t, hs, call{method: "PUT", path: "/v1/agents/t147", token: alice, body: `{"repository":"` + repo + `"}`})
		var p gen.Problem
		_ = json.Unmarshal(b, &p)
		if p.Detail != nil {
			return st, *p.Detail
		}
		return st, ""
	}
	for _, c := range []struct {
		repo, via string
	}{{"Org/rw", ""}, {"org-b/rw", "org-b"}, {"ORG-B/rw", "ORG-B"}} {
		st, detail := up(c.repo)
		if strings.Contains(detail, "GitHub") || strings.Contains(detail, "installed") || len(gh.vias) != 2 ||
			slices.ContainsFunc(gh.vias, func(v string) bool { return !strings.EqualFold(v, c.via) }) {
			t.Errorf("%s: %d %s, asked via %q, want %q", c.repo, st, detail, gh.vias, c.via)
		}
	}
	// What bob, no admin, may choose from: those a start isn't refused for, among those granted to him.
	bob, _ := s.Tokens.Issue(bobID, time.Hour)
	owners := func() (l gen.OwnerList) {
		t.Helper()
		st, _, b := do(t, hs, call{method: "GET", path: "/v1/owners", token: bob})
		if err := json.Unmarshal(b, &l); st != 200 || err != nil {
			t.Fatalf("owners: %d %s", st, b)
		}
		return l
	}
	organizations(bobID)
	if l := owners(); len(l.Owners) != 0 || l.Others {
		t.Errorf("owners, none granted: %+v", l)
	}
	organizations(bobID, "org-b", "org-c")
	if l := owners(); !slices.Equal(l.Owners, []string{"org-b"}) {
		t.Errorf("owners, granted org-b, and org-c, which isn't ready: %+v", l)
	}
	organizations(bobID, "org", "org-b", "org-c", "org-d")
	if l := owners(); !slices.Equal(l.Owners, []string{"org", "org-b"}) || l.Others {
		t.Errorf("owners, with the catalog's own: %+v", l)
	}
	// An organization's repositories (plans/granted-organizations.md, step D), for whoever may work there: private ones
	// and all, asked through its own installation; refused before GitHub is asked.
	reached := func(owner, tok string) (int, http.Header, []byte) {
		gh.vias = nil
		return do(t, hs, call{method: "GET", path: "/v1/owners/" + owner + "/repositories", token: tok})
	}
	was := gh.repos
	gh.repos = append(slices.Clone(was), "org-b/Alpha", "org-b/.github")
	if st, _, b := reached("ORG-B", bob); st != 200 || strings.TrimSpace(string(b)) != `{"repositories":["Alpha","rw"]}` ||
		len(gh.vias) != 1 || !strings.EqualFold(gh.vias[0], "org-b") {
		t.Errorf("org-b's repositories: %d %s, via %q", st, b, gh.vias)
	}
	gh.err = errors.New("down")
	st, h, b := reached("org-b", bob)
	problem(t, "the repositories, GitHub down", st, h, b, 503, gen.Unavailable)
	gh.err, gh.repos = nil, []string{}
	if st, _, b := reached("org-b", bob); st != 200 || strings.TrimSpace(string(b)) != `{"repositories":[]}` {
		t.Errorf("no repository: %d %s", st, b)
	}
	gh.repos = was
	organizations(bobID, "org-c", "org-d")
	for _, c := range []struct {
		what, owner, tok string
		status           int
		code             gen.ProblemCode
	}{{"not granted", "org-b", bob, 403, gen.Forbidden}, {"not ready", "org-c", bob, 409, gen.Conflict}, {"not installed", "org-d", bob, 409, gen.Conflict},
		{"not a login", "-x", bob, 400, gen.Invalid}, {"without a token", "org-b", "", 401, gen.Unauthenticated}} {
		st, h, b := reached(c.owner, c.tok)
		problem(t, "the repositories, "+c.what, st, h, b, c.status, c.code)
		if len(gh.vias) != 0 {
			t.Errorf("%s: GitHub asked", c.what)
		}
	}
	organizations(bobID, "org", "org-b", "org-c", "org-d")
	if st, _, _ := do(t, hs, call{method: "GET", path: "/v1/owners"}); st != 401 {
		t.Errorf("owners, without a token: %d", st)
	}
	for repo, want := range map[string]string{
		"org-c/rw": "Angband's installation on org-c isn't accepted (WrongAccount: said so)",
		"org-d/rw": "Angband isn't installed on org-d",
	} {
		if st, detail := up(repo); st != 409 || !strings.Contains(detail, want) || len(gh.vias) != 0 {
			t.Errorf("%s: %d %s (GitHub asked %d times), want 409 %q, GitHub not asked", repo, st, detail, len(gh.vias), want)
		}
	}

	// Step 17: a catalog with no installation of its own. The organization it named is no longer installed; an
	// object's still is, through its own placeholder; the list has the objects only.
	cm := must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Get(ctx, "catalog", metav1.GetOptions{}))
	cm.Data["grants.yaml"] = strings.NewReplacer(`clientId: x, installationId: "1", owner: Org, privateKey: K, `, "",
		`clientId: x, installationId: "1", privateKey: K, `, "").Replace(cm.Data["grants.yaml"])
	must[*corev1.ConfigMap](t)(kc.CoreV1().ConfigMaps("default").Update(ctx, cm, metav1.UpdateOptions{}))
	if strings.Contains(cm.Data["grants.yaml"], "installationId") {
		t.Fatalf("the template catalog: %s", cm.Data["grants.yaml"])
	}
	if st, detail := up("Org/rw"); st != 409 || !strings.Contains(detail, "Angband isn't installed on Org") || len(gh.vias) != 0 {
		t.Errorf("the catalog's former owner: %d %s", st, detail)
	}
	if st, detail := up("org-b/rw"); strings.Contains(detail, "installed") || len(gh.vias) != 2 || gh.vias[0] != "org-b" {
		t.Errorf("org-b, with a template catalog: %d %s, via %q", st, detail, gh.vias)
	}
	if l := owners(); !slices.Equal(l.Owners, []string{"org-b"}) || l.Others {
		t.Errorf("owners, with a template catalog: %+v", l)
	}
	// The list (an admin's: TestAnthropicLinks lists an old catalog's) has no catalog's own.
	if in, objs, err := s.known(ctx); err != nil || len(catalogOwners(in)) != 0 || !in.Template || len(objs) != 2 {
		t.Errorf("known, with a template catalog: %+v %d %v", in, len(objs), err)
	}
}
