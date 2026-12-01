package authz

import (
	"reflect"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The typed decoding keeps what the spike's JSON round trip produced, and still refuses malformed grants
// (an unreadable grant denies its agent).
func TestGrantFromUnstructured(t *testing.T) {
	obj := func(spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
			"metadata": map[string]any{"name": "a1", "namespace": "ns", "generation": int64(3)},
			"spec":     spec,
		}}
	}
	g, err := grantFromUnstructured(obj(map[string]any{
		"secrets": []any{"GITHUB_APP_RO"}, "hosts": []any{"api.github.com"},
		"expiresAt": "2026-12-01T10:00:00Z",
		"scopes":    map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []any{"r1", "r2"}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	want := &AgentGrant{Namespace: "ns", Name: "a1", Generation: 3, Spec: AgentGrantSpec{
		Secrets: []string{"GITHUB_APP_RO"}, Hosts: []string{"api.github.com"}, ExpiresAt: &exp,
		Scopes: map[string]Scope{"GITHUB_APP_RO": {Repositories: []string{"r1", "r2"}}},
	}}
	if !g.Spec.ExpiresAt.Equal(exp) {
		t.Fatalf("expiresAt %v", g.Spec.ExpiresAt)
	}
	g.Spec.ExpiresAt, want.Spec.ExpiresAt = nil, nil
	if !reflect.DeepEqual(g, want) {
		t.Fatalf("got %+v\nwant %+v", g, want)
	}

	// No expiry, no scopes: nil, as before.
	g, err = grantFromUnstructured(obj(map[string]any{"secrets": []any{}, "hosts": []any{"x.io"}}))
	if err != nil || g.Spec.ExpiresAt != nil || g.Spec.Scopes != nil {
		t.Fatalf("got %+v, %v", g, err)
	}

	for name, spec := range map[string]map[string]any{
		"bad time":       {"secrets": []any{}, "hosts": []any{"x.io"}, "expiresAt": "tomorrow"},
		"hosts a string": {"secrets": []any{}, "hosts": "x.io"},
	} {
		if _, err := grantFromUnstructured(obj(spec)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
