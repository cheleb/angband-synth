package v1alpha1

import (
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RunAs is a trigger's policy: whose identity its runs act with (plans/phase-7g-users.md, decision 10).
// +kubebuilder:validation:Enum=federated;labeller;labeller-or-federated
type RunAs string

const (
	// Since step 15d every run is its labeller's, who must be a user: in their namespace. RunAs says which access it uses.

	// RunAsFederated: the organization's access, which an admin must have granted the labeller on the repository's
	// organization, for runs (before 15d: no one's, in the shared agents' namespace).
	RunAsFederated RunAs = "federated"
	// RunAsLabeller (the default): the labeller's own choices, else the cluster's defaults (their subscription).
	RunAsLabeller RunAs = "labeller"
	// RunAsLabellerOrFederated: the same as labeller since 15d (before: federated for a labeller who isn't a user).
	RunAsLabellerOrFederated RunAs = "labeller-or-federated"
)

// MaxRepositories is how many Repositories angband-controller can watch: its one AgentGrant names them all, and a
// scope holds at most that many (AgentGrant's CRD).
const MaxRepositories = 32

// Repository is a GitHub repository whose labelled issues start runs (plans/phase-8-api-and-web.md, decision 23). Its
// name follows from owner/repo (RepositoryName), so a repository has at most one. angband-users gives
// angband-controller access to it, and says in status.conditions[Ready] whether it's watched; an agent can work on a
// repository that has none.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="Repository",type=string,JSONPath=`.spec.repository`
// +kubebuilder:printcolumn:name="Triggers",type=string,JSONPath=`.spec.triggers[*].label`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name == self.spec.repository.lowerAscii().replace('/', '.').replace('_', '--')",message="the name follows from spec.repository: lower case, / as a dot, _ as two dashes"
type Repository struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec RepositorySpec `json:"spec"`
	// +optional
	Status RepositoryStatus `json:"status,omitempty"`
}

// RepositorySpec is the repository on GitHub, who declared it, and its triggers.
// +kubebuilder:validation:XValidation:rule="has(self.profile) || !has(self.triggers) || self.triggers.all(t, has(t.profile))",message="a trigger without a profile needs the repository's"
type RepositorySpec struct {
	// owner/repo on GitHub.
	// +required
	// +kubebuilder:validation:MaxLength=140
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9_-]*/[A-Za-z0-9_-][A-Za-z0-9._-]*$`
	Repository string `json:"repository"`

	// The id of the user who declared it; none for one the chart renders (an admin's).
	// +optional
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`
	DeclaredBy string `json:"declaredBy,omitempty"`

	// The profile of its triggers that name none.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Profile string `json:"profile,omitempty"`

	// The labels that start a run, each once.
	// +optional
	// +listType=map
	// +listMapKey=label
	// +kubebuilder:validation:MaxItems=16
	Triggers []RepositoryTrigger `json:"triggers,omitempty"`
}

// RepositoryTrigger is a label that starts a run: with this profile, this command.
type RepositoryTrigger struct {
	// The GitHub label, but the three the controller puts on an issue itself. No comma: GitHub's search by label
	// separates them with one.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=50
	// +kubebuilder:validation:Pattern=`^[^,]+$`
	// +kubebuilder:validation:XValidation:rule="!(self in ['angband:running', 'angband:done', 'angband:failed'])",message="the controller's own label"
	Label string `json:"label"`

	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Profile string `json:"profile,omitempty"`

	// The command's arguments, each a template that fills in one whole argument ({{.Task}}, {{.Number}}, {{.Title}},
	// {{.URL}}, {{.Owner}}, {{.Repo}}): never shell text.
	// +required
	// +listType=atomic
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=4096
	Command []string `json:"command"`

	// +optional
	// +kubebuilder:default=labeller
	RunAs RunAs `json:"runAs,omitempty"`
}

// The Ready condition's reasons, for a Repository (angband-users writes them, angband-api reads them).
const (
	ReasonWatched          = "Watched"
	ReasonNoTriggers       = "NoTriggers"
	ReasonInvalid          = "Invalid"
	ReasonTooMany          = "TooMany"
	ReasonNotInstalled     = "NotInstalled" // no installation names its owner (step 14b)
	ReasonWaitingForGrant  = "WaitingForGrant"
	ReasonGrantNotAccepted = "GrantNotAccepted"
)

// RepositoryStatus is what angband-users made of the Repository, and the runs angband-controller has there.
type RepositoryStatus struct {
	// The generation last reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Ready: its triggers are valid here and angband-controller has access to it (False with the reason otherwise).
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// The issues whose run is going: not ended, or its end not on the issue yet. angband-controller writes them, each
	// before it starts the run. Without the Repository the controller couldn't report it, so angband-api doesn't remove one
	// that has any.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=1000
	Running []int64 `json:"running,omitempty"`
}

// RepositoryList is a list of Repositories.
// +kubebuilder:object:root=true
type RepositoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Repository `json:"items"`
}

// RepositoryName is the name of owner/repo's Repository (the CRD holds it to this): GitHub's names ignore case, and
// Kubernetes' have no underscore.
func RepositoryName(repository string) string {
	return strings.NewReplacer("/", ".", "_", "--").Replace(strings.ToLower(repository))
}
