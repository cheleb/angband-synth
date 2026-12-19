package authz

import (
	"maps"
	"sync"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// Federated is each user's grants of the organization's access, by organization (User spec.federated: step 15 of
// plans/several-organizations.md), fed by an informer on Users. A grant taken back is seen without a restart.
type Federated struct {
	mu sync.RWMutex
	m  map[string]map[string]v1alpha1.FederatedAccess
}

func NewFederated() *Federated {
	return &Federated{m: map[string]map[string]v1alpha1.FederatedAccess{}}
}

// Upsert reads a User's grants; it says whether they changed (the grants' status then needs a new look).
func (f *Federated) Upsert(u *unstructured.Unstructured) bool {
	var obj v1alpha1.User
	var grants map[string]v1alpha1.FederatedAccess
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &obj); err == nil {
		grants = obj.Spec.Federated // an unreadable User grants nothing
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	before, had := f.m[u.GetName()]
	if len(grants) == 0 {
		delete(f.m, u.GetName())
		return had
	}
	f.m[u.GetName()] = maps.Clone(grants)
	return !maps.Equal(before, grants)
}

// Delete forgets a removed User; it says whether it had any grant.
func (f *Federated) Delete(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, had := f.m[name]
	delete(f.m, name)
	return had
}

// Of is a user's grants (a copy; nil: none).
func (f *Federated) Of(user string) map[string]v1alpha1.FederatedAccess {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return maps.Clone(f.m[user])
}
