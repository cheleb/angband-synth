package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AgentImage is an image agents may run (plans/agent-image-list.md): one the chart's configuration names, or one an admin
// adds through angband-api. angband-users inspects it, in a short pod on it with no secret, token or network, and writes
// what it has: the version of the agent image contract, and its harnesses. A profile is then given one that has its harness.
//
// Where it may come from is the chart's agents.images.registries: the admission policy angband-images, for kubectl too.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=aimg
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Harnesses",type=string,JSONPath=`.status.harnesses`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 63 && self.metadata.name.matches('^[a-z0-9]([a-z0-9-]*[a-z0-9])?$')",message="the name is a DNS label: its inspection's pod has it"
type AgentImage struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec AgentImageSpec `json:"spec"`
	// +optional
	Status AgentImageStatus `json:"status,omitempty"`
}

// AgentImageSpec is the image, and when it was last asked to be inspected.
type AgentImageSpec struct {
	// The image by its full name: its registry, its path, and a tag or a digest (docker.io/library/angband-agent-claude:dev,
	// never angband-agent-claude:dev), so that the registries allowed can be told from it.
	// +required
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^(localhost(:[0-9]{1,5})?|[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:[0-9]{1,5})?|[a-z0-9]([a-z0-9-]*[a-z0-9])?:[0-9]{1,5})(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[a-f0-9]{64})$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="an image's name doesn't change: add the other one"
	// +kubebuilder:validation:XValidation:rule="!self.startsWith('docker.io/') || self.split('/').size() > 2",message="Docker Hub's own images are docker.io/library/<name>"
	Image string `json:"image"`

	// Set to now to inspect it again: a tag may name another image since.
	// +optional
	RequestedAt *metav1.Time `json:"requestedAt,omitempty"`
}

// AgentImageStatus is written by angband-users.
type AgentImageStatus struct {
	// Ready: whether agents can run it. Unknown while it's inspected.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// The version of the agent image contract it follows.
	// +optional
	Contract int `json:"contract,omitempty"`

	// The harnesses it has, by the names profiles use.
	// +optional
	// +listType=set
	Harnesses []string `json:"harnesses,omitempty"`

	// What the name meant when it was inspected: sha256:….
	// +optional
	Digest string `json:"digest,omitempty"`

	// +optional
	InspectedAt *metav1.Time `json:"inspectedAt,omitempty"`
}

// AgentImageList is a list of AgentImages.
// +kubebuilder:object:root=true
type AgentImageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentImage `json:"items"`
}
