package controller

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kfake "k8s.io/client-go/kubernetes/fake"

	"github.com/cheleb/angband-synth/internal/agent"
)

// Step 14b: a run's grant names its repository as the watched list does, spelled as it is (the admission policy
// compares strings).
func TestRunsNameAsTheWatchedList(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "angband-controller-repositories", Namespace: "agents"},
		Data: map[string]string{"repos": "Org-A/x,short,org-b/y"}}
	k := &KubeRuns{Agents: &agent.Client{KC: kfake.NewClientset(cm), Namespace: "agents"}, Repositories: cm.Name}
	for _, c := range []struct{ owner, repo, want string }{
		{"org-a", "x", "Org-A/x"},
		{"org-b", "y", "org-b/y"},
		{"org-a", "short", ""}, // the short name
		{"org-c", "z", ""},     // not watched: the policy refuses it
	} {
		got, err := k.scoped(t.Context(), c.owner, c.repo)
		if err != nil || got != c.want {
			t.Errorf("%s/%s: %q %v, want %q", c.owner, c.repo, got, err, c.want)
		}
	}
	if got, err := (&KubeRuns{Agents: k.Agents}).scoped(t.Context(), "org-a", "x"); got != "" || err != nil {
		t.Errorf("without the list: %q %v", got, err)
	}
	if _, err := (&KubeRuns{Agents: k.Agents, Repositories: "missing"}).scoped(t.Context(), "org-a", "x"); err == nil {
		t.Error("an unread list: no error")
	}
}

// Step 14c: an owner the watched list names in full is asked with its own placeholder, every call of its own: those
// under /repos/{owner}/, and those that don't say it (GraphQL, an account by number).
func TestEachOwnerItsPlaceholder(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "list", Namespace: "agents"},
		Data: map[string]string{"repos": "Org-A/x,org-b/y,short"}}
	k := &KubeRuns{Agents: &agent.Client{KC: kfake.NewClientset(cm), Namespace: "agents"}, Repositories: cm.Name}
	named, err := k.Named(t.Context())
	if err != nil || len(named) != 2 || !named["org-a"] || !named["org-b"] {
		t.Fatalf("named %v %v", named, err)
	}
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+" "+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	g := &GitHub{BaseURL: srv.URL, Token: "ANGBAND_PH_T", HTTP: srv.Client(), Named: named}
	_ = g.Comment(t.Context(), "org-b", "y", 1, "hi")
	_ = g.Comment(t.Context(), "Org-A", "x", 1, "hi")
	_ = g.Comment(t.Context(), "cat", "short", 1, "hi")
	_, _ = g.LastEdited(t.Context(), "org-b", "y", 1)
	_, _ = g.PermissionOf(t.Context(), "org-b", "y", 7)
	want := []string{
		"/repos/org-b/y/issues/1/comments ANGBAND_PH_T__ORG_B",
		"/repos/Org-A/x/issues/1/comments ANGBAND_PH_T__ORG_A",
		"/repos/cat/short/issues/1/comments ANGBAND_PH_T",
		"/graphql ANGBAND_PH_T__ORG_B",
		"/user/7 ANGBAND_PH_T__ORG_B",
	}
	if len(seen) < len(want) || !slices.Equal(seen[:len(want)], want) {
		t.Errorf("calls %q, want %q first", seen, want)
	}
}
