package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Anthropic organizations added by an admin (plans/catalog-free-organizations.md, step 17e, decision 7): angband-api
// writes the object as the admin, labelled as its own; the admission policy holds it to that, with no endpoint of
// its own (tokenUrl, audience: an operator's). The boundary is the organization's federation rule, set up by its own
// admins in the Anthropic Console: an organization that doesn't trust this cluster is only refused.

var (
	orgIDRE   = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	ruleIDRE  = regexp.MustCompile(`^fdrl_[A-Za-z0-9]{8,59}$`)
	wrkspcRE  = regexp.MustCompile(`^wrkspc_[A-Za-z0-9]{8,57}$`)
	svcAcctRE = regexp.MustCompile(`^svac_[A-Za-z0-9]{8,59}$`)
)

// anthropicAsAdmin is the AnthropicOrganization objects as the calling admin.
func anthropicAsAdmin(ctx context.Context) dynamic.ResourceInterface {
	return sessionOf(ctx).agents.Dyn.Resource(v1alpha1.AnthropicOrganizationResource)
}

// links are the organizations linked to each Anthropic organization, or Google Cloud project (what of gives), by its
// name: their owners, sorted.
func (s *Server) links(ctx context.Context, of func(v1alpha1.GitHubInstallationSpec) string) (map[string][]string, error) {
	_, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, o := range objs {
		if to := of(o.Spec); to != "" {
			out[to] = append(out[to], o.Spec.Owner)
		}
	}
	for _, l := range out {
		slices.Sort(l)
	}
	return out, nil
}

func anthropicLink(s v1alpha1.GitHubInstallationSpec) string { return s.Anthropic }

// AddAnthropicOrganization writes an AnthropicOrganization with these IDs; angband-authz checks it.
func (s *Server) AddAnthropicOrganization(ctx context.Context, req gen.AddAnthropicOrganizationRequestObject) (gen.AddAnthropicOrganizationResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	switch {
	case b == nil || !dnsLabelRE.MatchString(b.Name):
		return nil, invalid("name: Angband's name for it, a DNS label (a-z, 0-9, -)")
	case !orgIDRE.MatchString(b.OrganizationId):
		return nil, invalid("organizationId: the organization's ID, in its Anthropic Console")
	case !ruleIDRE.MatchString(b.FederationRuleId):
		return nil, invalid("federationRuleId: its federation rule's ID, fdrl_…")
	case b.WorkspaceId != nil && !wrkspcRE.MatchString(*b.WorkspaceId):
		return nil, invalid("workspaceId: wrkspc_…, or none")
	case b.ServiceAccountId != nil && !svcAcctRE.MatchString(*b.ServiceAccountId):
		return nil, invalid("serviceAccountId: svac_…, or none")
	}
	spec := map[string]any{"organizationId": b.OrganizationId, "federationRuleId": b.FederationRuleId}
	if b.WorkspaceId != nil {
		spec["workspaceId"] = *b.WorkspaceId
	}
	if b.ServiceAccountId != nil {
		spec["serviceAccountId"] = *b.ServiceAccountId
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "AnthropicOrganization",
		"metadata": map[string]any{"name": b.Name, "labels": map[string]any{createdByLabel: "angband-api"},
			"annotations": map[string]any{onboardedByAnno: sessionOf(ctx).user.ID}},
		"spec": spec,
	}}
	if _, err := anthropicAsAdmin(ctx).Create(ctx, u, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil, conflict("Angband knows an Anthropic organization %s already: choose another name", b.Name)
		}
		return nil, s.anthropicFailure("create", b.Name, err)
	}
	s.Log.Info("anthropic organization: added", "anthropic", b.Name, "by", sessionOf(ctx).user.ID)
	return gen.AddAnthropicOrganization201JSONResponse{Name: b.Name, State: gen.AnthropicOrganizationStateChecking,
		Managed: true, LinkedBy: []string{}}, nil
}

// RemoveAnthropicOrganization deletes one added here, that no organization links.
func (s *Server) RemoveAnthropicOrganization(ctx context.Context, req gen.RemoveAnthropicOrganizationRequestObject) (gen.RemoveAnthropicOrganizationResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	u, err := anthropicAsAdmin(ctx).Get(ctx, req.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: fmt.Sprintf("Angband knows no Anthropic organization %s", req.Name)}
	case err != nil:
		return nil, s.anthropicFailure("read", req.Name, err)
	}
	if u.GetLabels()[createdByLabel] != "angband-api" {
		return nil, conflict("%s wasn't added here: an operator removes it by hand", req.Name)
	}
	links, err := s.links(ctx, anthropicLink)
	if err != nil {
		return nil, err
	}
	if l := links[req.Name]; len(l) > 0 {
		return nil, conflict("%s is linked by %s: unlink it first", req.Name, strings.Join(l, ", "))
	}
	uid := u.GetUID()
	if err := anthropicAsAdmin(ctx).Delete(ctx, req.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		return nil, s.anthropicFailure("delete", req.Name, err)
	}
	s.Log.Info("anthropic organization: removed", "anthropic", req.Name, "by", sessionOf(ctx).user.ID)
	return gen.RemoveAnthropicOrganization204Response{}, nil
}

// anthropicFailure is Kubernetes refusing the admin, or failing: a refusal is the admission policy's, said as it is.
func (s *Server) anthropicFailure(op, name string, err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
		s.Log.Warn("anthropic organization: refused", "op", op, "anthropic", name, "err", err)
		return forbidden("%s", err.Error())
	}
	s.Log.Error("anthropic organization", "op", op, "anthropic", name, "err", err)
	return &Problem{Status: http.StatusInternalServerError, Code: gen.Internal, Detail: "angband-api failed: see its logs"}
}
