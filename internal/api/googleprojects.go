package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Google Cloud projects added and linked by an admin (plans/antigravity-harness.md, step 18e), as Anthropic organizations
// are (anthropicorgs.go): written as the admin, labelled as the API's; the admission policy holds them to that. The
// boundary is the project's workload identity pool: one that doesn't trust this cluster is only refused.

var (
	gcpProjectRE = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	gcpNumberRE  = regexp.MustCompile(`^[0-9]{6,20}$`)
	gcpPoolRE    = regexp.MustCompile(`^[a-z0-9-]{4,32}$`) // a provider's too
)

func googleAsAdmin(ctx context.Context) dynamic.ResourceInterface {
	return sessionOf(ctx).agents.Dyn.Resource(v1alpha1.GoogleCloudProjectResource)
}

func googleLink(s v1alpha1.GitHubInstallationSpec) string { return s.Google }

// googleCloudProjects are the objects, read with angband-api's own identity, by name.
func (s *Server) googleCloudProjects(ctx context.Context) ([]v1alpha1.GoogleCloudProject, error) {
	l, err := s.OwnDyn.Resource(v1alpha1.GoogleCloudProjectResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		s.Log.Warn("the Google Cloud projects: not read", "err", err)
		return nil, unavailable("angband-api can't read the Google Cloud projects: try again, or tell an admin")
	}
	objs := make([]v1alpha1.GoogleCloudProject, len(l.Items))
	for i := range l.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(l.Items[i].Object, &objs[i]); err != nil {
			s.Log.Warn("the Google Cloud projects: not read", "name", l.Items[i].GetName(), "err", err)
			return nil, unavailable("angband-api can't read the Google Cloud projects: try again, or tell an admin")
		}
	}
	slices.SortFunc(objs, func(a, b v1alpha1.GoogleCloudProject) int { return strings.Compare(a.Name, b.Name) })
	return objs, nil
}

// googleOf is a GoogleCloudProject as the API says it, with the organizations linked to it.
func googleOf(o *v1alpha1.GoogleCloudProject, linkedBy []string) gen.GoogleCloudProject {
	out := gen.GoogleCloudProject{Name: o.Name, Managed: o.Labels[createdByLabel] == "angband-api", LinkedBy: append([]string{}, linkedBy...)}
	switch c := meta.FindStatusCondition(o.Status.Conditions, "Accepted"); {
	case c == nil || c.ObservedGeneration != o.Generation:
		out.State = gen.GoogleCloudProjectStateChecking
	case c.Status == metav1.ConditionTrue:
		out.State = gen.GoogleCloudProjectStateReady
	default:
		out.State, out.Detail = gen.GoogleCloudProjectStateRefused, ptr(c.Reason+": "+c.Message)
	}
	return out
}

func (s *Server) googleStates(ctx context.Context) (map[string]gen.GoogleCloudProject, error) {
	objs, err := s.googleCloudProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]gen.GoogleCloudProject{}
	for i := range objs {
		out[objs[i].Name] = googleOf(&objs[i], nil)
	}
	return out, nil
}

// googleLinkOf is an object's link as the API says it.
func googleLinkOf(name string, projects map[string]gen.GoogleCloudProject) *gen.GoogleLink {
	if name == "" {
		return &gen.GoogleLink{State: gen.GoogleLinkStateNone}
	}
	p, ok := projects[name]
	if !ok {
		return &gen.GoogleLink{Name: ptr(name), State: gen.GoogleLinkStateMissing}
	}
	return &gen.GoogleLink{Name: ptr(name), State: gen.GoogleLinkState(p.State), Detail: p.Detail}
}

// ListGoogleCloudProjects is every project an organization may be linked to: names and states.
func (s *Server) ListGoogleCloudProjects(ctx context.Context, _ gen.ListGoogleCloudProjectsRequestObject) (gen.ListGoogleCloudProjectsResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	objs, err := s.googleCloudProjects(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.links(ctx, googleLink)
	if err != nil {
		return nil, err
	}
	out := gen.ListGoogleCloudProjects200JSONResponse{GoogleCloudProjects: []gen.GoogleCloudProject{}}
	for i := range objs {
		out.GoogleCloudProjects = append(out.GoogleCloudProjects, googleOf(&objs[i], links[objs[i].Name]))
	}
	return out, nil
}

// SetOrganizationGoogle links an organization to a project that is ready, or to none.
func (s *Server) SetOrganizationGoogle(ctx context.Context, req gen.SetOrganizationGoogleRequestObject) (gen.SetOrganizationGoogleResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	name := ""
	if req.Body != nil && req.Body.Name != nil {
		name = *req.Body.Name
	}
	if req.Body == nil || name != "" && !dnsLabelRE.MatchString(name) {
		return nil, invalid("name: a Google Cloud project's, Angband's name for it, or null")
	}
	to, err := s.linkables(ctx)
	if err != nil {
		return nil, err
	}
	if p, ok := to.google[name]; name != "" && !ok {
		return nil, conflict("Angband knows no Google Cloud project %s: an admin adds it, once it trusts this cluster", name)
	} else if name != "" && p.State != gen.GoogleCloudProjectStateReady {
		return nil, conflict("the Google Cloud project %s isn't ready (%s): it must trust this cluster first", name, p.State)
	}
	out, err := s.setLink(ctx, req.Owner, "google", name)
	if err != nil {
		return nil, err
	}
	return gen.SetOrganizationGoogle200JSONResponse(organizationOf(out, to)), nil
}

// AddGoogleCloudProject writes a GoogleCloudProject with these IDs; angband-authz checks it.
func (s *Server) AddGoogleCloudProject(ctx context.Context, req gen.AddGoogleCloudProjectRequestObject) (gen.AddGoogleCloudProjectResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	switch {
	case b == nil || !dnsLabelRE.MatchString(b.Name):
		return nil, invalid("name: Angband's name for it, a DNS label (a-z, 0-9, -)")
	case !gcpProjectRE.MatchString(b.ProjectId):
		return nil, invalid("projectId: the project's ID, in the Google Cloud console")
	case !gcpNumberRE.MatchString(b.ProjectNumber):
		return nil, invalid("projectNumber: the project's number, digits only")
	case !gcpPoolRE.MatchString(b.Pool):
		return nil, invalid("pool: its workload identity pool's ID")
	case !gcpPoolRE.MatchString(b.Provider):
		return nil, invalid("provider: the pool's provider's ID")
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "GoogleCloudProject",
		"metadata": map[string]any{"name": b.Name, "labels": map[string]any{createdByLabel: "angband-api"},
			"annotations": map[string]any{onboardedByAnno: sessionOf(ctx).user.ID}},
		"spec": map[string]any{"projectId": b.ProjectId, "projectNumber": b.ProjectNumber, "pool": b.Pool, "provider": b.Provider},
	}}
	if _, err := googleAsAdmin(ctx).Create(ctx, u, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil, conflict("Angband knows a Google Cloud project %s already: choose another name", b.Name)
		}
		return nil, s.googleFailure("create", b.Name, err)
	}
	s.Log.Info("google cloud project: added", "project", b.Name, "by", sessionOf(ctx).user.ID)
	return gen.AddGoogleCloudProject201JSONResponse{Name: b.Name, State: gen.GoogleCloudProjectStateChecking, Managed: true, LinkedBy: []string{}}, nil
}

// RemoveGoogleCloudProject deletes one added here, that no organization links.
func (s *Server) RemoveGoogleCloudProject(ctx context.Context, req gen.RemoveGoogleCloudProjectRequestObject) (gen.RemoveGoogleCloudProjectResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	u, err := googleAsAdmin(ctx).Get(ctx, req.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: fmt.Sprintf("Angband knows no Google Cloud project %s", req.Name)}
	case err != nil:
		return nil, s.googleFailure("read", req.Name, err)
	}
	if u.GetLabels()[createdByLabel] != "angband-api" {
		return nil, conflict("%s wasn't added here: an operator removes it by hand", req.Name)
	}
	links, err := s.links(ctx, googleLink)
	if err != nil {
		return nil, err
	}
	if l := links[req.Name]; len(l) > 0 {
		return nil, conflict("%s is linked by %s: unlink it first", req.Name, strings.Join(l, ", "))
	}
	uid := u.GetUID()
	if err := googleAsAdmin(ctx).Delete(ctx, req.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		return nil, s.googleFailure("delete", req.Name, err)
	}
	s.Log.Info("google cloud project: removed", "project", req.Name, "by", sessionOf(ctx).user.ID)
	return gen.RemoveGoogleCloudProject204Response{}, nil
}

// googleFailure is Kubernetes refusing the admin, or failing: a refusal is the admission policy's, said as it is.
func (s *Server) googleFailure(op, name string, err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
		s.Log.Warn("google cloud project: refused", "op", op, "project", name, "err", err)
		return forbidden("%s", err.Error())
	}
	s.Log.Error("google cloud project", "op", op, "project", name, "err", err)
	return &Problem{Status: http.StatusInternalServerError, Code: gen.Internal, Detail: "angband-api failed: see its logs"}
}
