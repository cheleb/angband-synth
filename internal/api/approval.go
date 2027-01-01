package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Someone who owns a GitHub organization onboards it themselves, once an admin accepts
// (plans/organization-requests.md, step B). The approval is a GitHubInstallation the admin writes, as themselves, with
// an onboarder and no App. Its onboarder, who has no right on these objects, then makes the App and installs it: the
// API writes both for them, with its own identity, held by the admission policy (angband-api-installations) to
// completing what an admin approved, once. Who is asking, and whether it's still time, are checked here only.

// approvalTTL is how long an approval waits for its App; then an admin accepts again. A variable for the tests.
var approvalTTL = time.Hour

const approvedByAnno = "angband.io/approved-by"

func approvalEnds(o *v1alpha1.GitHubInstallation) time.Time {
	return o.CreationTimestamp.Add(approvalTTL)
}

// isApproval is whether an object is an approval whose App isn't made yet.
func isApproval(o *v1alpha1.GitHubInstallation) bool {
	return o.Spec.Onboarder != "" && o.Spec.ClientID == ""
}

// onboarding is an organization the caller was accepted to onboard, read with the API's identity; nil for any other.
func (s *Server) onboarding(ctx context.Context, owner string) (*v1alpha1.GitHubInstallation, error) {
	if s.Onboarding == nil {
		return nil, noOnboarding()
	}
	u, err := s.OwnDyn.Resource(v1alpha1.GitHubInstallationResource).Get(ctx, strings.ToLower(owner), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	var o v1alpha1.GitHubInstallation
	if err == nil {
		err = runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &o)
	}
	if err != nil {
		s.Log.Warn("organizations: an onboarding not read", "owner", owner, "err", err)
		return nil, unavailable("angband-api can't read the organizations: try again, or tell an admin")
	}
	if o.Spec.Onboarder != sessionOf(ctx).user.ID || o.Labels[createdByLabel] != CreatedByAPI {
		return nil, nil
	}
	return &o, nil
}

// approval is the caller's approval on an organization, its App still to make; nil when they have none: then it's an
// admin's to onboard.
func (s *Server) approval(ctx context.Context, owner string) (*v1alpha1.GitHubInstallation, error) {
	o, err := s.onboarding(ctx, owner)
	switch {
	case err != nil || o == nil:
		return nil, err
	case !isApproval(o):
		return nil, conflict("%s has its App already: install it, or ask an admin", owner)
	case !time.Now().Before(approvalEnds(o)):
		return nil, conflict("your approval for %s is over (it lasts %s): ask an admin to accept it again", owner, approvalTTL)
	}
	return o, nil
}

// complete writes one part of an onboarding, its App or its installation, for its onboarder, with the API's own
// identity: the admission policy takes nothing else from it.
func (s *Server) complete(ctx context.Context, o *v1alpha1.GitHubInstallation, patch map[string]any) (*v1alpha1.GitHubInstallation, error) {
	// The same object, not one of that name approved since; its version may have moved (angband-authz's status).
	md, _ := patch["metadata"].(map[string]any)
	if md == nil {
		md = map[string]any{}
		patch["metadata"] = md
	}
	md["uid"] = string(o.UID)
	b, err := json.Marshal(patch)
	if err != nil {
		return nil, err
	}
	u, err := s.OwnDyn.Resource(v1alpha1.GitHubInstallationResource).Patch(ctx, o.Name, types.MergePatchType, b, metav1.PatchOptions{})
	if err != nil {
		return nil, err
	}
	var out v1alpha1.GitHubInstallation
	return &out, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &out)
}

// ApproveOrganization accepts a user's request to onboard an organization, as the admin asking, and grants it to them.
// Again for the same user, while it lasts: nothing changes. Once over: a new one.
func (s *Server) ApproveOrganization(ctx context.Context, req gen.ApproveOrganizationRequestObject) (gen.ApproveOrganizationResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil || !ownerRE.MatchString(req.Owner) {
		return nil, invalid("user: an Angband user's id; owner: a GitHub organization's login")
	}
	who, ok := s.Users.ByID(req.Body.User.String())
	if !ok {
		return nil, conflict("%s isn't an active user", req.Body.User)
	}
	catalog, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	name := strings.ToLower(req.Owner)
	var o *v1alpha1.GitHubInstallation
	for i := range objs {
		if objs[i].Name == name {
			o = &objs[i]
		}
	}
	if o != nil && isApproval(o) && o.Labels[createdByLabel] == CreatedByAPI {
		if time.Now().Before(approvalEnds(o)) && o.Spec.Onboarder != who.ID {
			return nil, conflict("someone else was accepted to onboard %s: remove it first", req.Owner)
		}
		if !time.Now().Before(approvalEnds(o)) {
			if err := s.withdraw(ctx, o); err != nil {
				return nil, err
			}
			o = nil
		}
	} else if err := taken(req.Owner, catalog, objs); err != nil {
		return nil, err
	}
	if o == nil {
		u, err := asAdmin(ctx).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": v1alpha1.GroupVersion.String(), "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": name, "labels": map[string]any{createdByLabel: CreatedByAPI},
				"annotations": map[string]any{approvedByAnno: sessionOf(ctx).user.ID, onboardedByAnno: who.ID}},
			"spec": map[string]any{"owner": req.Owner, "onboarder": who.ID},
		}}, metav1.CreateOptions{})
		switch {
		case apierrors.IsAlreadyExists(err):
			return nil, conflict("Angband knows %s already: look again", req.Owner)
		case err != nil:
			return nil, s.orgFailure("approve", req.Owner, err)
		}
		o = &v1alpha1.GitHubInstallation{}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, o); err != nil {
			return nil, s.orgFailure("read", req.Owner, err)
		}
		s.Log.Info("organization: onboarding approved", "owner", req.Owner, "onboarder", who.ID, "by", sessionOf(ctx).user.ID)
	}
	// Theirs to work in, once it's ready. Failing here, the approval stays: accepting again carries on.
	if _, err := s.setOrganization(ctx, req.Body.User, name, true); err != nil {
		return nil, err
	}
	return gen.ApproveOrganization200JSONResponse(onboardingOf(o)), nil
}

// withdraw deletes an approval whose App isn't made, as the admin asking, and takes back the grant that came with it.
func (s *Server) withdraw(ctx context.Context, o *v1alpha1.GitHubInstallation) error {
	// As it was read: if its App was made meanwhile, it isn't an approval any more.
	if err := asAdmin(ctx).Delete(ctx, o.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr(o.UID), ResourceVersion: ptr(o.ResourceVersion)}}); err != nil && !apierrors.IsNotFound(err) {
		if apierrors.IsConflict(err) {
			return conflict("%s changed meanwhile: look again", o.Spec.Owner)
		}
		return s.orgFailure("delete", o.Spec.Owner, err)
	}
	s.Log.Info("organization: approval withdrawn", "owner", o.Spec.Owner, "onboarder", o.Spec.Onboarder, "by", sessionOf(ctx).user.ID)
	id, err := uuid.Parse(o.Spec.Onboarder)
	if err != nil {
		return nil
	}
	if _, err := s.setOrganization(ctx, id, o.Name, false); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// onboardingOf is an organization as its onboarder sees it: not its links, an admin's.
func onboardingOf(o *v1alpha1.GitHubInstallation) gen.Organization {
	out := organizationOf(o, linkables{})
	out.Anthropic, out.Google = nil, nil
	return out
}

// ListOnboardings is the organizations an admin accepted the caller to onboard, done or not.
func (s *Server) ListOnboardings(ctx context.Context, _ gen.ListOnboardingsRequestObject) (gen.ListOnboardingsResponseObject, error) {
	out := gen.ListOnboardings200JSONResponse{Organizations: []gen.Organization{}}
	if s.Onboarding == nil {
		return out, nil
	}
	_, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	for i := range objs {
		if o := &objs[i]; o.Spec.Onboarder == sessionOf(ctx).user.ID && o.Labels[createdByLabel] == CreatedByAPI {
			out.Organizations = append(out.Organizations, onboardingOf(o))
		}
	}
	return out, nil
}

// Whether the caller owns an organization on GitHub, before they ask an admin for it: GitHub's authorization code flow
// again, as the web login, with read:org. The login itself still asks for nothing. GitHub's token is used for two
// questions, whose it is and their role there, then forgotten.

const ownershipScope = "read:org"

// mayAsk refuses an organization nobody can ask for: one Angband knows.
func (s *Server) mayAsk(ctx context.Context, owner string) error {
	switch {
	case s.Onboarding == nil:
		return noOnboarding()
	case s.Web == nil:
		return noWebLogin()
	case !ownerRE.MatchString(owner):
		return invalid("owner: a GitHub organization's login")
	}
	catalog, objs, err := s.known(ctx)
	if err != nil {
		return err
	}
	if taken(owner, catalog, objs) != nil {
		return conflict("%s is in Angband already, or being onboarded: ask an admin", owner)
	}
	return nil
}

// StartOwnershipCheck is where to send the browser.
func (s *Server) StartOwnershipCheck(ctx context.Context, req gen.StartOwnershipCheckRequestObject) (gen.StartOwnershipCheckResponseObject, error) {
	if err := s.mayAsk(ctx, req.Owner); err != nil {
		return nil, err
	}
	if err := checkWebLogin(req.Body); err != nil {
		return nil, err
	}
	return gen.StartOwnershipCheck200JSONResponse{
		AuthorizationUrl: s.GitHub.AuthorizeURL(s.Config.Get().GitHub, s.Web.callback, req.Body.State, req.Body.CodeChallenge, ownershipScope)}, nil
}

// FinishOwnershipCheck asks GitHub, with the code's token, whose it is and their role in the organization.
func (s *Server) FinishOwnershipCheck(ctx context.Context, req gen.FinishOwnershipCheckRequestObject) (gen.FinishOwnershipCheckResponseObject, error) {
	if err := s.mayAsk(ctx, req.Owner); err != nil {
		return nil, err
	}
	tok, gu, err := s.exchange(ctx, req.Body)
	if err != nil {
		return nil, err
	}
	me := sessionOf(ctx).user
	if gu.ID != me.GitHubID {
		s.Log.Warn("organization: the ownership of another account", "user", me.ID, "github", gu.Login)
		return nil, forbidden("GitHub answered for %s, and you're %s here: sign in to GitHub as %s", gu.Login, me.GitHub, me.GitHub)
	}
	m, err := s.GitHub.Membership(ctx, s.Config.Get().GitHub, tok, req.Owner)
	if err != nil {
		s.Log.Error("organization: ownership", "owner", req.Owner, "err", err)
		return nil, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't answer: try again"}
	}
	s.Log.Info("organization: ownership asked", "owner", req.Owner, "user", me.ID, "role", m.Role)
	return gen.FinishOwnershipCheck200JSONResponse{Owner: m.Organization, Role: m.Role}, nil
}
