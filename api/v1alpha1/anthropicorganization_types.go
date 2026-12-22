package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AnthropicOrganization is an Anthropic organization whose federation rule trusts this cluster's angband-authz
// (plans/anthropic-organizations.md, decision 1): the IDs angband-authz exchanges its ServiceAccount token with for
// that organization's access tokens. Nothing in it is secret: federation needs none. A GitHubInstallation names one in
// spec.anthropic (decision 2), and the organization's Claude access (federated) on its repositories is this one's.
// angband-authz checks it (decision 5): one exchange with its IDs, written as status.conditions[Accepted].
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=anthorg
// +kubebuilder:printcolumn:name="Organization",type=string,JSONPath=`.spec.organizationId`
// +kubebuilder:printcolumn:name="Workspace",type=string,JSONPath=`.spec.workspaceId`
// +kubebuilder:printcolumn:name="Accepted",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 63 && self.metadata.name.matches('^[a-z0-9]([a-z0-9-]*[a-z0-9])?$')",message="the name is a DNS label: GitHubInstallations name it"
type AnthropicOrganization struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec AnthropicOrganizationSpec `json:"spec"`
	// +optional
	Status AnthropicOrganizationStatus `json:"status,omitempty"`
}

// AnthropicOrganizationSpec is what the token exchange names, as the catalog's anthropic-wif source does. The token
// endpoint and audience are the catalog's.
type AnthropicOrganizationSpec struct {
	// The Anthropic organization's ID.
	// +required
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9-]+$`
	OrganizationID string `json:"organizationId"`

	// Its federation rule that trusts this cluster's angband-authz (fdrl_…).
	// +required
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^fdrl_[A-Za-z0-9]{8,}$`
	FederationRuleID string `json:"federationRuleId"`

	// The workspace the tokens are for (wrkspc_…), which Anthropic's usage and bills group by.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^wrkspc_[A-Za-z0-9]{8,}$`
	WorkspaceID string `json:"workspaceId,omitempty"`

	// The service account the tokens act as (svac_…), if the rule wants one named.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^svac_[A-Za-z0-9]{8,}$`
	ServiceAccountID string `json:"serviceAccountId,omitempty"`
	// Audience, if set, is the audience of angband-authz's token for this organization's federation rule, in place
	// of the catalog's anthropic-wif secret's (plans/catalog-free-organizations.md, decision 2).
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Audience string `json:"audience,omitempty"`
	// TokenURL, if set, is where its tokens are exchanged, in place of the catalog's: https, on a host angband-authz
	// may send identity material to (api.anthropic.com, or one its Deployment adds), or the object is refused.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern=`^https://`
	TokenURL string `json:"tokenUrl,omitempty"`
}

// AnthropicOrganizationStatus is written by angband-authz.
type AnthropicOrganizationStatus struct {
	// Accepted: whether Anthropic exchanged angband-authz's token with these IDs, at the last check. Only an accepted
	// one gives tokens (step 16b).
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// AnthropicOrganizationList is a list of AnthropicOrganizations.
// +kubebuilder:object:root=true
type AnthropicOrganizationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AnthropicOrganization `json:"items"`
}
