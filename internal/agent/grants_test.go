package agent

import (
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func fakeGrants(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{GrantGVR: "AgentGrantList"}, objs...)
}

func grantObject(name string, labels map[string]any) *unstructured.Unstructured {
	meta := map[string]any{"name": name, "namespace": "ns"}
	if labels != nil {
		meta["labels"] = labels
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
		"metadata": meta, "spec": map[string]any{"secrets": []any{}, "expiresAt": "2026-01-01T00:00:00Z"}}}
}

// TestGrantWriter (decision 33): with a writer, a grant is written with it, never with the caller's client, and carries
// its labels, a grant from before them included.
func TestGrantWriter(t *testing.T) {
	caller, writer := fakeGrants(grantObject("a", nil)), fakeGrants(grantObject("a", nil))
	c := &Client{Dyn: caller, Namespace: "ns", Grants: writer, GrantLabels: map[string]string{"angband.io/created-by": "angband-api", "angband.io/user": "u1"}}
	at, err := c.Extend(t.Context(), "a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range caller.Actions() {
		if a.GetVerb() != "get" && a.GetVerb() != "list" && a.GetVerb() != "watch" {
			t.Errorf("the caller's client wrote: %s", a.GetVerb())
		}
	}
	g, err := writer.Resource(GrantGVR).Namespace("ns").Get(t.Context(), "a", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if e, _, _ := unstructured.NestedString(g.Object, "spec", "expiresAt"); e != at.Format(time.RFC3339) {
		t.Errorf("expiresAt %s, want %s", e, at.Format(time.RFC3339))
	}
	if l := g.GetLabels(); l["angband.io/created-by"] != "angband-api" || l["angband.io/user"] != "u1" {
		t.Errorf("labels %v: the writer's are missing", l)
	}
}

// Without a writer, a user's kubeconfig that may no longer write grants says where they're written.
func TestGrantForbidden(t *testing.T) {
	d := fakeGrants(grantObject("a", nil))
	d.PrependReactor("patch", "agentgrants", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(GrantGVR.GroupResource(), "a", nil)
	})
	_, err := (&Client{Dyn: d, Namespace: "ns"}).Extend(t.Context(), "a", time.Hour)
	if err == nil || !strings.Contains(err.Error(), "angband-api") {
		t.Errorf("err %v, want a word on angband-api", err)
	}
}
