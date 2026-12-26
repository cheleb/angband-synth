package v1alpha1

import (
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// UserState is where a user stands (plans/phase-8-api-and-web.md, decision 20). Only an active user has a
// namespace's bindings and personal secrets.
// +kubebuilder:validation:Enum=pending;active;suspended
type UserState string

const (
	UserPending   UserState = "pending"
	UserActive    UserState = "active"
	UserSuspended UserState = "suspended"
)

// User is an Angband user (plans/phase-8-api-and-web.md, decision 20). Its name is the user's id, a lowercase UUID:
// their namespace is angband-u-<id>. angband-users renders from an active User what follows from it (the namespace,
// its policies, ConfigMaps and bindings, the personal ExternalSecrets); deleting it keeps the namespace.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="GitHub",type=string,JSONPath=`.spec.github`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.spec.state`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$')",message="the name is the user's id: a lowercase UUID"
type User struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec UserSpec `json:"spec"`
	// +optional
	Status UserStatus `json:"status,omitempty"`
}

// UserSpec is who the user is on GitHub and in Kubernetes, and their state.
// +kubebuilder:validation:XValidation:rule="!has(self.kube) || (has(self.kube.user) != has(self.kube.group))",message="kube names exactly one of user and group"
type UserSpec struct {
	// The GitHub account's numeric id: what a login is matched to (a handle can be renamed).
	// +required
	// +kubebuilder:validation:Minimum=1
	GitHubID int64 `json:"githubId"`

	// The GitHub handle: a label's author is matched to it, ignoring case.
	// +required
	// +kubebuilder:validation:MaxLength=39
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`
	GitHub string `json:"github"`

	// Who Kubernetes authenticates as this user, for kubectl (the kubeconfig's way). Optional: through angband-api a
	// user is angband:user:<id>, whether they have one or not.
	// +optional
	Kube *UserKube `json:"kube,omitempty"`

	// pending (signed up, not approved), active, or suspended. The chart leaves it out (active, by default): what an
	// admin decides through angband-api then isn't a difference ArgoCD would put back.
	// +optional
	// +kubebuilder:default=active
	State UserState `json:"state,omitempty"`

	// Federated is the organization's Claude access an admin grants this user (plans/several-organizations.md,
	// step 15), per GitHub organization: its login, lower-cased, to what it covers. Without an entry, the user's
	// agents and runs on that organization's repositories use their own subscription. Only an admin sets it, through
	// angband-api; the chart never renders it, so ArgoCD leaves it as it is.
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z0-9]([a-z0-9-]{0,37}[a-z0-9])?$'))",message="a key is a GitHub organization's login, lower-cased"
	Federated map[string]FederatedAccess `json:"federated,omitempty"`

	// Organizations are the GitHub organizations an admin grants this user to work in (plans/granted-organizations.md):
	// their logins, lower-cased. On any other's repositories, whatever the user's access on GitHub, angband-api refuses
	// their agents and declarations, and angband-controller the runs their labels ask for.
	// Only an admin sets them, through angband-api; the chart never renders them, so ArgoCD leaves them as they are.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=39
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([a-z0-9-]{0,37}[a-z0-9])?$`
	Organizations []string `json:"organizations,omitempty"`
}

// FederatedAccess is what the organization's Claude access covers for one user in one GitHub organization: their
// agents, the runs their labels start, or both. An entry covers at least one: none is no entry.
// +kubebuilder:validation:XValidation:rule="has(self.agents) && self.agents || has(self.runs) && self.runs",message="an entry covers agents, runs or both; to grant neither, remove it"
type FederatedAccess struct {
	// +optional
	Agents bool `json:"agents,omitempty"`
	// +optional
	Runs bool `json:"runs,omitempty"`
}

// UserKube is a Kubernetes subject: a user or a group, exactly one.
type UserKube struct {
	// +optional
	// +kubebuilder:validation:MinLength=1
	User string `json:"user,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1
	Group string `json:"group,omitempty"`
}

// UserStatus is what angband-users made of the User.
type UserStatus struct {
	// The user's namespace, once rendered.
	// +optional
	Namespace string `json:"namespace,omitempty"`

	// The generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Ready: everything that follows from the User is in place (False with the reason otherwise).
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// UserList is a list of Users.
// +kubebuilder:object:root=true
type UserList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []User `json:"items"`
}

// UserNamespace is the namespace of the user with this id.
func UserNamespace(id string) string { return "angband-u-" + id }

// UserIdentityPrefix starts the Kubernetes user name angband-api acts as for a user (decisions 9 and 20). Nobody
// authenticates with it: only an impersonation, which angband-users' list allows name by name, makes it.
const UserIdentityPrefix = "angband:user:"

// UserIdentity is the Kubernetes user name angband-api impersonates for the user with this id.
func UserIdentity(id string) string { return UserIdentityPrefix + id }

// UserSecretName is the Secret (and ExternalSecret) of a user's value of one personal key, in the personal secrets'
// namespace.
func UserSecretName(id, key string) string {
	return "angband-user-" + id + "-" + strings.ReplaceAll(strings.ToLower(key), "_", "-")
}
