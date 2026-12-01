// Package v1alpha1 holds the angband.io/v1alpha1 API types.
// +kubebuilder:object:generate=true
// +groupName=angband.io
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// GroupVersion is the API group and version of these types.
var GroupVersion = schema.GroupVersion{Group: "angband.io", Version: "v1alpha1"}

// AgentGrantResource is the AgentGrant resource, for dynamic clients and informers.
var AgentGrantResource = GroupVersion.WithResource("agentgrants")

// AddToScheme registers the types with a scheme.
func AddToScheme(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &AgentGrant{}, &AgentGrantList{})
	metav1AddToGroupVersion(s)
	return nil
}
