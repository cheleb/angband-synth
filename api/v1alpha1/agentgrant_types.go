package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func metav1AddToGroupVersion(s *runtime.Scheme) { metav1.AddToGroupVersion(s, GroupVersion) }

// AgentGrant says what one agent may do. Its name is the agent (the pod label angband.io/agent), in the agent's
// namespace. The API server checks its shape; angband-authz checks its meaning against the secret catalog
// (known secrets, scopes within their ceiling) and reports it in status.conditions[Accepted]. A grant only
// references and narrows secrets defined in the catalog; it can never define or widen one.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=ag
// +kubebuilder:printcolumn:name="Accepted",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].reason`
// +kubebuilder:printcolumn:name="Secrets",type=string,JSONPath=`.spec.secrets`
// +kubebuilder:printcolumn:name="Expires",type=date,JSONPath=`.spec.expiresAt`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$') && size(self.metadata.name) <= 63",message="the name is the agent (pod label angband.io/agent): a DNS label, at most 63 characters"
type AgentGrant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec AgentGrantSpec `json:"spec"`
	// +optional
	Status AgentGrantStatus `json:"status,omitempty"`
}

// AgentGrantSpec is what the agent may use and reach.
// +kubebuilder:validation:XValidation:rule="!has(self.scopes) || self.scopes.all(k, k in self.secrets)",message="every scope must name one of the granted secrets"
type AgentGrantSpec struct {
	// Secret names from the catalog (angband-grants in the egress namespace). May be empty.
	// +required
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[A-Z][A-Z0-9_]*$`
	Secrets []string `json:"secrets"`

	// Hosts the agent may reach at all ("*.example.com" allowed). No scheme, port or path.
	// +required
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`
	Hosts []string `json:"hosts"`

	// Optional. After this time every request of the agent is denied.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`

	// Optional per-secret narrowing (github-app secrets), within the secret's ceiling.
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	Scopes map[string]Scope `json:"scopes,omitempty"`
}

// Scope narrows a github-app secret for one agent.
type Scope struct {
	// Repositories by name: owner/repo, or a short name, which means the catalog's own installation (decision 5 of
	// plans/several-organizations.md). An owner/repo of another organization goes through its GitHubInstallation.
	// +required
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=140
	// +kubebuilder:validation:items:Pattern=`^([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?/)?[A-Za-z0-9._-]+$`
	Repositories []string `json:"repositories"`
}

// AgentGrantStatus is written by angband-authz.
type AgentGrantStatus struct {
	// Accepted: whether the grant is valid against the current catalog. A grant that isn't accepted denies
	// everything for its agent.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// AgentGrantList is a list of AgentGrants.
// +kubebuilder:object:root=true
type AgentGrantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentGrant `json:"items"`
}
