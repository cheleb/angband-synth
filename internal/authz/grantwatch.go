package authz

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// AgentGrantGVR is the AgentGrant resource (CRD deploy/crds/angband.io_agentgrants.yaml).
var AgentGrantGVR = v1alpha1.AgentGrantResource

// grantFromUnstructured reads an AgentGrant from the dynamic informer into the typed API, then into the
// internal grant.
func grantFromUnstructured(u *unstructured.Unstructured) (*AgentGrant, error) {
	var obj v1alpha1.AgentGrant
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &obj); err != nil {
		return nil, fmt.Errorf("agentgrant %s/%s: %w", u.GetNamespace(), u.GetName(), err)
	}
	spec := AgentGrantSpec{Secrets: obj.Spec.Secrets, Hosts: obj.Spec.Hosts}
	if obj.Spec.ExpiresAt != nil {
		t := obj.Spec.ExpiresAt.Time
		spec.ExpiresAt = &t
	}
	if obj.Spec.Scopes != nil {
		spec.Scopes = make(map[string]Scope, len(obj.Spec.Scopes))
		for k, v := range obj.Spec.Scopes {
			spec.Scopes[k] = Scope{Repositories: v.Repositories}
		}
	}
	return &AgentGrant{Namespace: obj.Namespace, Name: obj.Name, Generation: obj.Generation, Spec: spec,
		Repo: obj.Annotations[AnnotationRepo], CreatedBy: obj.Labels[LabelCreatedBy]}, nil
}

// acceptedCondition is the Accepted condition currently on the object (empty map if none).
// retryUnreachable is how soon an object whose check couldn't reach GitHub or Anthropic is checked again.
const retryUnreachable = 20 * time.Second

// unreachable are the objects whose Accepted condition, for their current generation, says reason (Unreachable): those
// to check again soon.
func unreachable(objs []any, reason string) []string {
	var out []string
	for _, o := range objs {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			continue
		}
		if c := acceptedCondition(u); c["reason"] == reason && c["observedGeneration"] == u.GetGeneration() {
			out = append(out, u.GetName())
		}
	}
	return out
}

func acceptedCondition(u *unstructured.Unstructured) map[string]any {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "Accepted" {
			return m
		}
	}
	return map[string]any{}
}

// StatusWriter keeps status.conditions[Accepted] of each AgentGrant in line with CheckGrant.
// It writes only when something changed, so its own status updates don't loop.
type StatusWriter struct {
	Dyn    dynamic.Interface
	Log    *slog.Logger
	Policy func() *Policy
	Now    func() time.Time
	UserOf func(namespace string) string // the namespace's user, for personal secrets (nil: none)
	// FederatedOf is a user's grants of the organization's access (nil: none).
	FederatedOf func(user string) map[string]v1alpha1.FederatedAccess
}

func (w *StatusWriter) Sync(u *unstructured.Unstructured) {
	g, err := grantFromUnstructured(u)
	ok, reason, msg := false, "Invalid", ""
	if err != nil {
		msg = err.Error()
	} else {
		if w.UserOf != nil {
			g.User = w.UserOf(g.Namespace)
		}
		if w.FederatedOf != nil && g.User != "" {
			g.Federated = w.FederatedOf(g.User)
		}
		ok, reason, msg = CheckGrant(w.Policy(), g)
	}
	status := "False"
	if ok {
		status = "True"
	}
	cur := acceptedCondition(u)
	gen := u.GetGeneration()
	curGen, _ := cur["observedGeneration"].(int64)
	if cur["status"] == status && cur["reason"] == reason && cur["message"] == msg && curGen == gen {
		return
	}
	lastTransition := cur["lastTransitionTime"]
	if cur["status"] != status || lastTransition == nil {
		lastTransition = metav1.NewTime(w.Now()).UTC().Format(time.RFC3339)
	}
	cond := map[string]any{"type": "Accepted", "status": status, "reason": reason, "message": msg,
		"observedGeneration": gen, "lastTransitionTime": lastTransition}
	upd := u.DeepCopy()
	if err := unstructured.SetNestedSlice(upd.Object, []any{cond}, "status", "conditions"); err != nil {
		w.Log.Error("agentgrant status", "grant", u.GetNamespace()+"/"+u.GetName(), "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := w.Dyn.Resource(AgentGrantGVR).Namespace(u.GetNamespace()).UpdateStatus(ctx, upd, metav1.UpdateOptions{}); err != nil {
		// A conflict means a newer version is on its way through the informer, which will call Sync again.
		w.Log.Warn("agentgrant status not written", "grant", u.GetNamespace()+"/"+u.GetName(), "err", err)
		return
	}
	w.Log.Info("agentgrant status", "grant", u.GetNamespace()+"/"+u.GetName(), "accepted", status, "reason", reason, "message", msg)
}
