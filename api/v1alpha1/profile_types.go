package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Profile is what an agent started with it may use and reach (plans/phase-8-api-and-web.md, decision 32): the secrets
// its grant holds, the hosts it may reach, and its image. Its name is the one `angband up --profile` and the start form
// give. One comes from the chart's agents.profiles (no declaredBy), or is declared by an admin through angband-api.
//
// It chooses within the boundary and never widens it: its hosts must be among the chart's providers, and a profile that
// triggers may use holds no person's secret. The schema holds what it can say alone; the admission policy
// angband-profiles holds the rest, against the chart's providers (for kubectl too).
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`
// +kubebuilder:printcolumn:name="Secrets",type=string,JSONPath=`.spec.secrets`
// +kubebuilder:printcolumn:name="Hosts",type=string,JSONPath=`.spec.hosts`
// +kubebuilder:printcolumn:name="Triggers",type=boolean,JSONPath=`.spec.triggers`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$') && size(self.metadata.name) <= 63",message="a profile's name: lower-case letters, digits and dashes, 63 at most"
type Profile struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec ProfileSpec `json:"spec"`
}

// ProfileSpec is internal/agent's Profile, and whether triggers may use it.
// +kubebuilder:validation:XValidation:rule="!has(self.repoScoped) || self.repoScoped.all(s, has(self.secrets) && s in self.secrets)",message="repoScoped: each one of its secrets"
type ProfileSpec struct {
	// The coding agent it runs, one of the chart's agents.harnesses: claude when empty. Its agents get that harness's
	// credentials, and no other's (plans/profile-harness.md).
	// +optional
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Harness string `json:"harness,omitempty"`

	// The agent image; when empty, its harness's, or the cluster's default (the chart's agents.image) for claude.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	Image string `json:"image,omitempty"`

	// The catalog secrets the agent's grant holds, by name.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:Pattern=`^[A-Z][A-Z0-9_]*$`
	// +kubebuilder:validation:items:MaxLength=128
	Secrets []string `json:"secrets,omitempty"`

	// Those of secrets narrowed to the agent's repository (the grant's scopes).
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=128
	RepoScoped []string `json:"repoScoped,omitempty"`

	// The hosts the agent may reach: each one a provider's (the admission policy).
	// +required
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Hosts []string `json:"hosts"`

	// Environment variables, each set to a placeholder (ANGBAND_PH_…), never a value: whatever a profile says, an
	// agent can't be given a secret this way.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=64
	Env []ProfileEnv `json:"env,omitempty"`

	// The workspace, when it needs more room than the cluster's default: a build's caches.
	// +optional
	Workspace *ProfileWorkspace `json:"workspace,omitempty"`

	// Whether a Repository's trigger may use it (what the chart's controller.profiles said). It then holds no person's
	// secret: the admission policy.
	// +optional
	Triggers bool `json:"triggers,omitempty"`

	// The id of the admin who declared it through angband-api; none for one from the chart (the configuration's).
	// +optional
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`
	DeclaredBy string `json:"declaredBy,omitempty"`
}

// ProfileEnv is an environment variable of the agent, and the placeholder it holds.
type ProfileEnv struct {
	// +required
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Za-z_][A-Za-z0-9_]*$`
	Name string `json:"name"`

	// +required
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^ANGBAND_PH_[A-Za-z0-9_]*$`
	Placeholder string `json:"placeholder"`
}

// ProfileWorkspace is what a profile may change of the workspace: its size.
type ProfileWorkspace struct {
	// A quantity, such as 10Gi.
	// +required
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="isQuantity(self) && quantity(self).isGreaterThan(quantity('0'))",message="a size, such as 10Gi"
	Size string `json:"size"`
}

// ProfileList is a list of Profiles.
// +kubebuilder:object:root=true
type ProfileList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Profile `json:"items"`
}
