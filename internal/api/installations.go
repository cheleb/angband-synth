package api

import (
	"context"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// installations are how the grants angband-api writes name a repository (step 14b): the catalog's owners and the
// GitHubInstallation objects', read with its own identity. Nil without a catalog to read (short names, as before 14b).
// Either one unread refuses the start or the extension: a short name could mean another organization's repository.
func (s *Server) installations(ctx context.Context) (*agent.Installations, error) {
	if s.Catalog == nil {
		return nil, nil
	}
	cm, err := s.Own.CoreV1().ConfigMaps(s.Catalog.Namespace).Get(ctx, s.Catalog.Name, metav1.GetOptions{})
	if err != nil {
		s.Log.Warn("the catalog: not read", "configmap", s.Catalog.Namespace+"/"+s.Catalog.Name, "err", err)
		return nil, unavailable("angband-api can't read the catalog: try again, or tell an admin")
	}
	in := &agent.Installations{}
	if in.Catalog, err = agent.CatalogOwners(cm.Data["grants.yaml"]); err != nil {
		s.Log.Warn("the catalog: not read", "err", err)
		return nil, unavailable("angband-api can't read the catalog: try again, or tell an admin")
	}
	l, err := s.OwnDyn.Resource(v1alpha1.GitHubInstallationResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		s.Log.Warn("the GitHub installations: not read", "err", err)
		return nil, unavailable("angband-api can't read the GitHub installations: try again, or tell an admin")
	}
	objs := make([]v1alpha1.GitHubInstallation, len(l.Items))
	for i := range l.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(l.Items[i].Object, &objs[i]); err != nil {
			s.Log.Warn("the GitHub installations: not read", "name", l.Items[i].GetName(), "err", err)
			return nil, unavailable("angband-api can't read the GitHub installations: try again, or tell an admin")
		}
	}
	in.AddObjects(objs)
	orgs, err := s.anthropicOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	in.AddAnthropic(orgs)
	return in, nil
}

// anthropicOrganizations are the AnthropicOrganization objects, read with angband-api's own identity, by name.
func (s *Server) anthropicOrganizations(ctx context.Context) ([]v1alpha1.AnthropicOrganization, error) {
	l, err := s.OwnDyn.Resource(v1alpha1.AnthropicOrganizationResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		s.Log.Warn("the Anthropic organizations: not read", "err", err)
		return nil, unavailable("angband-api can't read the Anthropic organizations: try again, or tell an admin")
	}
	objs := make([]v1alpha1.AnthropicOrganization, len(l.Items))
	for i := range l.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(l.Items[i].Object, &objs[i]); err != nil {
			s.Log.Warn("the Anthropic organizations: not read", "name", l.Items[i].GetName(), "err", err)
			return nil, unavailable("angband-api can't read the Anthropic organizations: try again, or tell an admin")
		}
	}
	slices.SortFunc(objs, func(a, b v1alpha1.AnthropicOrganization) int { return strings.Compare(a.Name, b.Name) })
	return objs, nil
}
