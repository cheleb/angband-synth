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

// UserResource is the (cluster-scoped) User resource.
var UserResource = GroupVersion.WithResource("users")

// RepositoryResource is the (cluster-scoped) Repository resource.
var RepositoryResource = GroupVersion.WithResource("repositories")

// ProfileResource is the (cluster-scoped) Profile resource.
var ProfileResource = GroupVersion.WithResource("profiles")

// GitHubInstallationResource is the (cluster-scoped) GitHubInstallation resource.
var GitHubInstallationResource = GroupVersion.WithResource("githubinstallations")

// AnthropicOrganizationResource is the (cluster-scoped) AnthropicOrganization resource.
var AnthropicOrganizationResource = GroupVersion.WithResource("anthropicorganizations")

// GoogleCloudProjectResource is the (cluster-scoped) GoogleCloudProject resource.
var GoogleCloudProjectResource = GroupVersion.WithResource("googlecloudprojects")

// AgentImageResource is the (cluster-scoped) AgentImage resource.
var AgentImageResource = GroupVersion.WithResource("agentimages")

// AddToScheme registers the types with a scheme.
func AddToScheme(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &AgentGrant{}, &AgentGrantList{}, &User{}, &UserList{},
		&Repository{}, &RepositoryList{}, &Profile{}, &ProfileList{}, &GitHubInstallation{}, &GitHubInstallationList{},
		&AnthropicOrganization{}, &AnthropicOrganizationList{}, &GoogleCloudProject{}, &GoogleCloudProjectList{},
		&AgentImage{}, &AgentImageList{})
	metav1AddToGroupVersion(s)
	return nil
}
