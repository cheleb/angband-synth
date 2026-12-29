package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GoogleCloudProject is a Google Cloud project whose workload identity pool trusts this cluster's angband-authz
// (plans/antigravity-harness.md, decision 7): the IDs angband-authz exchanges its ServiceAccount token with for that
// project's access tokens. Nothing in it is secret: federation needs none. A GitHubInstallation names one in spec.google
// (decision 12), and the organization's Gemini access (federated) on its repositories is this one's. angband-authz checks
// it: one exchange with its IDs, written as status.conditions[Accepted].
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=gcproj
// +kubebuilder:printcolumn:name="Project",type=string,JSONPath=`.spec.projectId`
// +kubebuilder:printcolumn:name="Location",type=string,JSONPath=`.spec.location`
// +kubebuilder:printcolumn:name="Accepted",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 63 && self.metadata.name.matches('^[a-z0-9]([a-z0-9-]*[a-z0-9])?$')",message="the name is a DNS label: GitHubInstallations name it"
type GoogleCloudProject struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec GoogleCloudProjectSpec `json:"spec"`
	// +optional
	Status GoogleCloudProjectStatus `json:"status,omitempty"`
}

// GoogleCloudProjectSpec is what the token exchange and the calls to Vertex AI name. The token endpoint isn't in it: it's
// Google's, always.
type GoogleCloudProjectSpec struct {
	// The project's ID, which the calls to Vertex AI name, and which pays for them.
	// +required
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`
	ProjectID string `json:"projectId"`

	// The project's number, which names its workload identity pool.
	// +required
	// +kubebuilder:validation:Pattern=`^[0-9]{6,20}$`
	ProjectNumber string `json:"projectNumber"`

	// Its workload identity pool.
	// +required
	// +kubebuilder:validation:Pattern=`^[a-z0-9-]{4,32}$`
	Pool string `json:"pool"`

	// The pool's provider that has this cluster's issuer and public keys.
	// +required
	// +kubebuilder:validation:Pattern=`^[a-z0-9-]{4,32}$`
	Provider string `json:"provider"`

	// Where Vertex AI answers.
	// +optional
	// +kubebuilder:default=global
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{1,30}$`
	Location string `json:"location,omitempty"`
}

// GoogleCloudProjectStatus is written by angband-authz.
type GoogleCloudProjectStatus struct {
	// Accepted: whether Google exchanged angband-authz's token with these IDs, at the last check. Only an accepted one
	// gives tokens (step 18d2). What the token may do is the project's IAM's to say: a missing role shows at the first call.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// GoogleCloudProjectList is a list of GoogleCloudProjects.
// +kubebuilder:object:root=true
type GoogleCloudProjectList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GoogleCloudProject `json:"items"`
}
