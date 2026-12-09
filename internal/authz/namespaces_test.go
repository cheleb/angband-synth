package authz

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNamespaces(t *testing.T) {
	ns := func(name string, labels map[string]string, deleting bool) *corev1.Namespace {
		n := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
		if deleting {
			n.DeletionTimestamp = &metav1.Time{}
		}
		return n
	}
	s := NewNamespaces()
	s.Upsert(ns("angband-agents", map[string]string{AgentNamespaceLabel: "true"}, false))
	s.Upsert(ns("angband-u-1", map[string]string{AgentNamespaceLabel: "true"}, false))
	s.Upsert(ns("default", nil, false))
	s.Upsert(ns("other", map[string]string{AgentNamespaceLabel: "yes"}, false))
	for name, want := range map[string]bool{"angband-agents": true, "angband-u-1": true, "default": false, "other": false, "absent": false} {
		if s.Has(name) != want {
			t.Errorf("%s: %v, want %v", name, !want, want)
		}
	}
	const alice = "a11ce000-0000-4000-8000-000000000001"
	s.Upsert(ns("angband-u-a", map[string]string{AgentNamespaceLabel: "true", UserLabel: alice}, false))
	s.Upsert(ns("angband-u-x", map[string]string{AgentNamespaceLabel: "true", UserLabel: "../" + alice}, false))
	s.Upsert(ns("elsewhere", map[string]string{UserLabel: alice}, false))
	for name, want := range map[string]string{"angband-u-a": alice, "angband-agents": "", "angband-u-x": "", "elsewhere": ""} {
		if got := s.User(name); got != want {
			t.Errorf("User(%s) = %q, want %q", name, got, want)
		}
	}
	s.Upsert(ns("angband-u-1", nil, false)) // the label removed
	s.Upsert(ns("angband-agents", map[string]string{AgentNamespaceLabel: "true"}, true))
	if s.Has("angband-u-1") || s.Has("angband-agents") {
		t.Error("an unlabelled or terminating namespace is still trusted")
	}
	s.Upsert(ns("angband-u-2", map[string]string{AgentNamespaceLabel: "true"}, false))
	s.Delete("angband-u-2")
	if s.Has("angband-u-2") {
		t.Error("a deleted namespace is still trusted")
	}
}
