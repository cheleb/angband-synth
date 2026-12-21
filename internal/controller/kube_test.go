package controller

import (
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
