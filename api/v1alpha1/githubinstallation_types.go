package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GitHubInstallation is a GitHub organization Angband works in, beyond the catalog's own (plans/several-organizations.md,
// decision 2): its GitHub App's installation there, and the store's Transit key that signs for that App. Its name is the
// organization's login, lower-cased, so an organization has at most one. angband-authz checks it (decision 3): it asks
// GitHub, as the App, whose installation it is, and writes status.conditions[Accepted]; True only when that account is
// the owner. A grant reaches an organization's repositories (scopes with owner/repo) only through an accepted one.
// One with no App yet is an admin's approval: its onboarder may make the App (plans/organization-requests.md).
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=ghi
// +kubebuilder:printcolumn:name="Owner",type=string,JSONPath=`.spec.owner`
// +kubebuilder:printcolumn:name="Installation",type=string,JSONPath=`.spec.installationId`
// +kubebuilder:printcolumn:name="Accepted",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Accepted")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name == self.spec.owner.lowerAscii()",message="the name is the owner, lower-cased: one object per organization"
type GitHubInstallation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec GitHubInstallationSpec `json:"spec"`
	// +optional
	Status GitHubInstallationStatus `json:"status,omitempty"`
}

// GitHubInstallationSpec says which App, installed where, and which key signs for it. None of it is secret: the key
// stays in the store.
// +kubebuilder:validation:XValidation:rule="self.owner == oldSelf.owner",message="owner can't change: create another object"
// +kubebuilder:validation:XValidation:rule="has(self.onboarder) == has(oldSelf.onboarder) && (!has(self.onboarder) || self.onboarder == oldSelf.onboarder)",message="onboarder can't change: create another object"
// +kubebuilder:validation:XValidation:rule="has(self.clientId) == has(self.signer)",message="clientId and signer go together: an App and its key"
// +kubebuilder:validation:XValidation:rule="has(self.clientId) || has(self.onboarder)",message="without an App (clientId, signer), onboarder says who will make it"
// +kubebuilder:validation:XValidation:rule="has(self.clientId) || !has(self.installationId)",message="an installation is an App's: clientId and signer first"
type GitHubInstallationSpec struct {
	// The organization's (or account's) login, as GitHub spells it.
	// +required
	// +kubebuilder:validation:MaxLength=39
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`
	Owner string `json:"owner"`

	// The user an admin accepted to onboard the organization, by id (plans/organization-requests.md): they make its App
	// on GitHub, and install it. None: an admin or an operator onboarded it.
	// +optional
	// +kubebuilder:validation:MaxLength=36
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`
	Onboarder string `json:"onboarder,omitempty"`

	// The App's client ID (Iv23…), or its numeric App ID: the App JWT's issuer. Empty until the onboarder has made the
	// App: not accepted meanwhile.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]+$`
	ClientID string `json:"clientId,omitempty"`

	// The App's installation on the owner. Empty until it's installed (the web UI's onboarding, step 14e): not accepted
	// meanwhile.
	// +optional
	// +kubebuilder:validation:MaxLength=20
	// +kubebuilder:validation:Pattern=`^[0-9]+$`
	InstallationID string `json:"installationId,omitempty"`

	// Where the App's key is: the store's Transit engine signs with it. Empty as long as clientId is.
	// +optional
	Signer InstallationSigner `json:"signer,omitzero"`

	// The AnthropicOrganization the organization's Claude access (federated) on the owner's repositories comes from
	// (plans/anthropic-organizations.md, decision 2), by name. None: no federation on them, only people's own
	// subscriptions. Read from step 16b.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`
	Anthropic string `json:"anthropic,omitempty"`

	// The GoogleCloudProject the organization's Gemini access (federated) on the owner's repositories comes from
	// (plans/antigravity-harness.md, decision 12), by name. None: no such access on them, whoever an admin granted it to.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`
	Google string `json:"google,omitempty"`
}

// InstallationSigner names the Transit key that signs the App's JWTs (github-app-<env>_<owner>, decision 9).
type InstallationSigner struct {
	// +required
	Transit TransitKey `json:"transit"`
}

// TransitKey is a key of the store's Transit engine, by name.
type TransitKey struct {
	// +required
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[a-z0-9][a-z0-9_-]*$`
	Key string `json:"key"`
}

// GitHubInstallationStatus is written by angband-authz.
type GitHubInstallationStatus struct {
	// Accepted: whether GitHub says this installation is the owner's, as this App. Grants reach the owner's
	// repositories only while it's True.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// GitHubInstallationList is a list of GitHubInstallations.
// +kubebuilder:object:root=true
type GitHubInstallationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GitHubInstallation `json:"items"`
}
