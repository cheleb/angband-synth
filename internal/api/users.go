package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/retry"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// Signing up and its approval (plans/phase-8-api-and-web.md, decisions 21 and 24, step 6a). The API creates a pending
// User with its own rights, after GitHub said who is asking. Everything an admin does, it does as that admin:
// Kubernetes' RBAC says who is one (the chart's api.admins), and an admission policy what each may change. The API
// can't make anyone active by itself.

const waiting = "you've asked to join: an admin has to approve you first"

// signupIDs is the space a signed-up user's id is drawn from (UUID version 5): the same GitHub account always gets
// the same id, so asking twice, even at once, makes one User, and one who comes back finds their namespace.
var signupIDs = uuid.MustParse("6f1b7c5e-2a0d-4c8e-9d43-5b1e0f7a9c21")

// SignupID is the id of the user a GitHub account signs up as.
func SignupID(githubID int64) string {
	return uuid.NewSHA1(signupIDs, fmt.Appendf(nil, "github:%d", githubID)).String()
}

func stateOf(s v1alpha1.UserState) gen.UserState {
	if s == "" {
		s = v1alpha1.UserActive
	}
	return gen.UserState(s)
}

// account is the user a GitHub account is, pending or active: nil if it isn't one. One who is suspended is refused,
// even if another User names the same account; two active ones are no one (which is meant?).
func (s *Server) account(gu *GitHubUser) (*userdir.User, error) {
	var active, pending []userdir.User
	for _, u := range s.Users.Accounts(gu.ID) {
		switch stateOf(u.State) {
		case gen.UserStateActive:
			active = append(active, u)
		case gen.UserStatePending:
			pending = append(pending, u)
		default:
			s.Log.Info("login: suspended", "user", u.ID, "github", gu.Login)
			return nil, &Problem{Status: http.StatusForbidden, Code: gen.UserSuspended, Detail: "an admin has suspended you"}
		}
	}
	switch {
	case len(active) > 1:
		s.Log.Error("login: more than one user for a GitHub account", "github", gu.Login, "githubId", gu.ID, "user", active[0].ID, "other", active[1].ID)
		return nil, &Problem{Status: http.StatusForbidden, Code: gen.NotAUser, Detail: "more than one user has your GitHub account: ask an admin"}
	case len(active) == 1:
		return &active[0], nil
	case len(pending) > 0:
		return &pending[0], nil
	}
	return nil, nil
}

// SignUp makes a GitHub account that isn't a user one, pending. For one that is already, it's a login.
func (s *Server) SignUp(ctx context.Context, req gen.SignUpRequestObject) (gen.SignUpResponseObject, error) {
	cfg := s.Config.Get()
	if !cfg.Signup.Enabled {
		return nil, &Problem{Status: http.StatusForbidden, Code: gen.Forbidden, Detail: "this Angband takes no sign-ups: ask an admin"}
	}
	gu, retry, err := s.githubAccount(ctx, req.Body)
	if err != nil {
		return nil, err
	}
	if gu == nil {
		return gen.SignUp202JSONResponse{RetryAfter: retry}, nil
	}
	u, err := s.account(gu)
	if err != nil {
		return nil, err
	}
	if u == nil {
		// Anyone with a GitHub account may ask: a bound, not exact (two at once), on what they can fill.
		if n := s.Users.Pending(); n >= cfg.maxPending() {
			s.Log.Error("signup: too many pending users", "pending", n, "github", gu.Login)
			return nil, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "too many people are waiting for an admin: try again later"}
		}
		if u, err = s.createPending(ctx, gu); err != nil {
			return nil, err
		}
	}
	tok, err := s.token(ctx, *u)
	if err != nil {
		return nil, err
	}
	return gen.SignUp200JSONResponse(*tok), nil
}

func (s *Server) createPending(ctx context.Context, gu *GitHubUser) (*userdir.User, error) {
	id := SignupID(gu.ID)
	users := s.OwnDyn.Resource(v1alpha1.UserResource)
	o, err := users.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "User", "metadata": map[string]any{"name": id},
		"spec": map[string]any{"githubId": gu.ID, "github": gu.Login, "state": string(v1alpha1.UserPending)},
	}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) { // asked twice at once
		o, err = users.Get(ctx, id, metav1.GetOptions{})
	}
	if err != nil {
		// The API's own rights, not the caller's: never "you may not".
		s.Log.Error("signup: create", "github", gu.Login, "githubId", gu.ID, "err", err)
		return nil, &Problem{Status: http.StatusInternalServerError, Code: gen.Internal, Detail: "angband-api failed: see its logs"}
	}
	x, err := userObject(o)
	if err != nil {
		return nil, err
	}
	u := userdir.Of(x)
	s.Users.Add(u) // their next call may come before the watch
	s.Log.Info("signup", "user", id, "github", gu.Login, "githubId", gu.ID, "state", u.State)
	if u.State == v1alpha1.UserSuspended {
		return nil, &Problem{Status: http.StatusForbidden, Code: gen.UserSuspended, Detail: "an admin has suspended you"}
	}
	return &u, nil
}

func userObject(o *unstructured.Unstructured) (*v1alpha1.User, error) {
	var u v1alpha1.User
	return &u, runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &u)
}

func userOf(u *v1alpha1.User) (gen.User, error) {
	id, err := uuid.Parse(u.Name)
	return gen.User{Id: id, Github: u.Spec.GitHub, GithubId: u.Spec.GitHubID, State: stateOf(u.Spec.State), CreatedAt: u.CreationTimestamp.UTC(),
		Federated: federatedOf(u.Spec.Federated), Organizations: organizationsOf(u.Spec.Organizations)}, err
}

// organizationsOf are the organizations a user is granted, in order.
func organizationsOf(l []string) []string {
	return append([]string{}, slices.Sorted(slices.Values(l))...)
}

// federatedOf is a user's grants of the organization's Claude and Gemini access, by organization.
func federatedOf(m map[string]v1alpha1.FederatedAccess) []gen.FederatedGrant {
	out := []gen.FederatedGrant{}
	for _, o := range slices.Sorted(maps.Keys(m)) {
		out = append(out, gen.FederatedGrant{Owner: o, Agents: m[o].Agents, Runs: m[o].Runs})
	}
	return out
}

// ListUsers is every user, as the admin asking: Kubernetes refuses anyone else.
func (s *Server) ListUsers(ctx context.Context, _ gen.ListUsersRequestObject) (gen.ListUsersResponseObject, error) {
	l, err := sessionOf(ctx).agents.Dyn.Resource(v1alpha1.UserResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := gen.ListUsers200JSONResponse{Users: []gen.User{}}
	for i := range l.Items {
		x, err := userObject(&l.Items[i])
		if err != nil {
			return nil, err
		}
		u, err := userOf(x)
		if err != nil {
			return nil, err
		}
		out.Users = append(out.Users, u)
	}
	rank := func(u gen.User) int {
		if u.State == gen.UserStatePending {
			return 0
		}
		return 1
	}
	slices.SortFunc(out.Users, func(a, b gen.User) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Github, b.Github))
	})
	return out, nil
}

// handleRE is a GitHub handle, as a User has it (the CRD's pattern).
var handleRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)

// AddUser makes a GitHub account a user, active, as the admin asking (decision 29): the web UI's approval of a
// registration, or an admin who knows a handle. GitHub says whose the handle is: what the caller says isn't trusted.
// Done twice, it's done once: the id comes from the account's number, as a sign-up's.
func (s *Server) AddUser(ctx context.Context, req gen.AddUserRequestObject) (gen.AddUserResponseObject, error) {
	ss := sessionOf(ctx)
	if req.Body == nil || !handleRE.MatchString(req.Body.Github) {
		return nil, invalid("github: a GitHub handle")
	}
	users := ss.agents.Dyn.Resource(v1alpha1.UserResource)
	// Only an admin may make the API ask GitHub: Kubernetes says who is one.
	if _, err := users.List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
		return nil, err
	}
	gu, err := s.GitHub.Person(ctx, s.Config.Get().GitHub, s.clientSecret(ctx), req.Body.Github)
	switch {
	case errors.Is(err, errNoSuchPerson):
		return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "GitHub has no person " + req.Body.Github}
	case err != nil:
		s.Log.Error("users: who is it", "github", req.Body.Github, "err", err)
		return nil, &Problem{Status: http.StatusServiceUnavailable, Code: gen.Unavailable, Detail: "GitHub didn't say who " + req.Body.Github + " is: try again"}
	case req.Body.GithubId != nil && *req.Body.GithubId != gu.ID:
		return nil, &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: fmt.Sprintf("on GitHub, %s is now account %d, not %d", gu.Login, gu.ID, *req.Body.GithubId)}
	}
	// Whoever the account is already, under another id too (a user listed in the values).
	id := SignupID(gu.ID)
	if us := s.Users.Accounts(gu.ID); len(us) > 0 {
		id = us[0].ID
	}
	o, err := users.Get(ctx, id, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		o, err = users.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": v1alpha1.GroupVersion.String(), "kind": "User", "metadata": map[string]any{"name": id},
			"spec": map[string]any{"githubId": gu.ID, "github": gu.Login, "state": string(v1alpha1.UserActive)},
		}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) { // two admins at once
			o, err = users.Get(ctx, id, metav1.GetOptions{})
		} else if err == nil {
			s.Log.Info("user added", "user", id, "github", gu.Login, "githubId", gu.ID, "by", ss.user.ID)
		}
	}
	if err != nil {
		return nil, err
	}
	x, err := userObject(o)
	if err != nil {
		return nil, err
	}
	if st := stateOf(x.Spec.State); st != gen.UserStateActive {
		todo := "approve them"
		if st == gen.UserStateSuspended {
			todo = "to let them back in, make them active"
		}
		return nil, &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: gu.Login + " is a user already, " + string(st) + ": " + todo}
	}
	s.Users.Add(userdir.Of(x)) // their login may come before the watch
	u, err := userOf(x)
	if err != nil {
		return nil, err
	}
	return gen.AddUser200JSONResponse(u), nil
}

// UpdateUser approves, suspends or lets back in a user, as the admin asking.
func (s *Server) UpdateUser(ctx context.Context, req gen.UpdateUserRequestObject) (gen.UpdateUserResponseObject, error) {
	ss := sessionOf(ctx)
	if req.Body == nil || !req.Body.State.Valid() {
		return nil, &Problem{Status: http.StatusBadRequest, Code: gen.Invalid, Detail: "state: active or suspended"}
	}
	if err := notSelf(ss, req.User); err != nil {
		return nil, err
	}
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"state": req.Body.State}})
	o, err := ss.agents.Dyn.Resource(v1alpha1.UserResource).Patch(ctx, req.User.String(), types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return nil, err
	}
	s.Log.Info("user changed", "user", o.GetName(), "state", req.Body.State, "by", ss.user.ID)
	x, err := userObject(o)
	if err != nil {
		return nil, err
	}
	u, err := userOf(x)
	if err != nil {
		return nil, err
	}
	return gen.UpdateUser200JSONResponse(u), nil
}

// SetUserFederated grants a user the organization's access (to Claude and Gemini, whichever it's linked to) in one GitHub organization, for their agents, their
// runs or both, or takes it back (neither), as the admin asking (plans/several-organizations.md, step 15). An admin
// may grant themselves: they may already give any trigger the organization's access. Only on an organization with an
// Anthropic organization (plans/anthropic-organizations.md, decision 8) or a Google Cloud project
// (plans/antigravity-harness.md, decision 11); taking it back, always.
func (s *Server) SetUserFederated(ctx context.Context, req gen.SetUserFederatedRequestObject) (gen.SetUserFederatedResponseObject, error) {
	ss := sessionOf(ctx)
	if req.Body == nil {
		return nil, invalid("agents and runs: true or false")
	}
	if !handleRE.MatchString(req.Owner) {
		return nil, invalid("owner: a GitHub organization's login")
	}
	owner := strings.ToLower(req.Owner)
	// A merge patch: null removes a field, and the organization's entry when it covers neither.
	on := func(b bool) any {
		if b {
			return true
		}
		return nil
	}
	agents, runs := req.Body.Agents != nil && *req.Body.Agents, req.Body.Runs != nil && *req.Body.Runs
	x, err := changeUser(ctx, ss.agents.Dyn.Resource(v1alpha1.UserResource), req.User.String(), func(x *v1alpha1.User) (map[string]any, error) {
		if x.Spec.State == v1alpha1.UserPending {
			return nil, conflict("%s is pending: approve them first", x.Spec.GitHub)
		}
		if !agents && !runs {
			return map[string]any{"federated": map[string]any{owner: nil}}, nil
		}
		in, err := s.installations(ctx)
		if err != nil {
			return nil, err
		}
		if why := in.NoAnthropic(req.Owner); why != "" {
			_, noGoogle, err := ss.agents.GoogleProjectOf(ctx, req.Owner)
			if err != nil {
				return nil, err
			}
			if noGoogle != "" && noGoogle != why {
				why += ", and " + noGoogle
			}
			if noGoogle != "" {
				return nil, conflict("%s: the organization's access there has nowhere to come from. Link it first (angband organizations anthropic|google %s <name>)", why, req.Owner)
			}
		}
		if !slices.Contains(x.Spec.Organizations, owner) {
			return nil, conflict("%s isn't granted %s: grant it first (angband users organizations %s %s grant)", x.Spec.GitHub, req.Owner, x.Spec.GitHub, req.Owner)
		}
		return map[string]any{"federated": map[string]any{owner: map[string]any{"agents": on(agents), "runs": on(runs)}}}, nil
	})
	if err != nil {
		return nil, err
	}
	s.Log.Info("user changed", "user", x.Name, "federated", owner, "agents", agents, "runs", runs, "by", ss.user.ID)
	s.Users.Set(userdir.Of(x)) // their next call may come before the watch
	u, err := userOf(x)
	if err != nil {
		return nil, err
	}
	return gen.SetUserFederated200JSONResponse(u), nil
}

// changeUser reads a User and merges into its spec what decide answers, if nothing changed in between. If something
// did, it reads again and decides again: most often it's only angband-users, writing its status after the change
// before. So another admin's change is neither lost nor decided over: an organization taken back meanwhile is refused.
func changeUser(ctx context.Context, users dynamic.ResourceInterface, id string, decide func(*v1alpha1.User) (map[string]any, error)) (*v1alpha1.User, error) {
	var x *v1alpha1.User
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		o, err := users.Get(ctx, id, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if x, err = userObject(o); err != nil {
			return err
		}
		spec, err := decide(x)
		if err != nil {
			return err
		}
		patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": x.ResourceVersion}, "spec": spec})
		if err != nil {
			return err
		}
		if o, err = users.Patch(ctx, id, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			return err
		}
		x, err = userObject(o)
		return err
	})
	if apierrors.IsConflict(err) {
		return nil, conflict("%s changed meanwhile: look again", x.Spec.GitHub)
	}
	if err != nil {
		return nil, err
	}
	return x, nil
}

// GrantUserOrganization grants a user a GitHub organization to work in, as the admin asking
// (plans/granted-organizations.md, step B): one Angband knows, ready or not. An admin may grant themselves.
func (s *Server) GrantUserOrganization(ctx context.Context, req gen.GrantUserOrganizationRequestObject) (gen.GrantUserOrganizationResponseObject, error) {
	u, err := s.setOrganization(ctx, req.User, req.Owner, true)
	if err != nil {
		return nil, err
	}
	return gen.GrantUserOrganization200JSONResponse(u), nil
}

// RevokeUserOrganization takes one back, with the organization's Claude and Gemini access there.
func (s *Server) RevokeUserOrganization(ctx context.Context, req gen.RevokeUserOrganizationRequestObject) (gen.RevokeUserOrganizationResponseObject, error) {
	u, err := s.setOrganization(ctx, req.User, req.Owner, false)
	if err != nil {
		return nil, err
	}
	return gen.RevokeUserOrganization200JSONResponse(u), nil
}

func (s *Server) setOrganization(ctx context.Context, id uuid.UUID, org string, grant bool) (gen.User, error) {
	ss := sessionOf(ctx)
	if !handleRE.MatchString(org) {
		return gen.User{}, invalid("owner: a GitHub organization's login")
	}
	owner := strings.ToLower(org)
	x, err := changeUser(ctx, ss.agents.Dyn.Resource(v1alpha1.UserResource), id.String(), func(x *v1alpha1.User) (map[string]any, error) {
		if grant {
			if x.Spec.State == v1alpha1.UserPending {
				return nil, conflict("%s is pending: approve them first", x.Spec.GitHub)
			}
			in, err := s.installations(ctx)
			if err != nil {
				return nil, err
			}
			if !in.AnyOwner() && !in.Known(owner) {
				return nil, conflict("Angband isn't installed on %s", org)
			}
		}
		// The list is written whole, over what was read: changeUser keeps another admin's change.
		l := slices.DeleteFunc(slices.Clone(x.Spec.Organizations), func(o string) bool { return o == owner })
		spec := map[string]any{}
		if grant {
			l = append(l, owner)
		} else {
			spec["federated"] = map[string]any{owner: nil}
		}
		slices.Sort(l)
		spec["organizations"] = l
		if len(l) == 0 {
			spec["organizations"] = nil
		}
		return spec, nil
	})
	if err != nil {
		return gen.User{}, err
	}
	s.Log.Info("user changed", "user", x.Name, "organization", owner, "granted", grant, "by", ss.user.ID)
	s.Users.Set(userdir.Of(x)) // their next call may come before the watch
	return userOf(x)
}

// RejectUser forgets a pending user, as the admin asking.
func (s *Server) RejectUser(ctx context.Context, req gen.RejectUserRequestObject) (gen.RejectUserResponseObject, error) {
	ss := sessionOf(ctx)
	users := ss.agents.Dyn.Resource(v1alpha1.UserResource)
	o, err := users.Get(ctx, req.User.String(), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	x, err := userObject(o)
	if err != nil {
		return nil, err
	}
	if x.Spec.State != v1alpha1.UserPending {
		return nil, &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: x.Spec.GitHub + " isn't pending but " + string(stateOf(x.Spec.State)) + ": suspend them instead"}
	}
	// As it was read: approved meanwhile, it isn't deleted.
	uid, rv := o.GetUID(), o.GetResourceVersion()
	err = users.Delete(ctx, o.GetName(), metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
	if apierrors.IsConflict(err) {
		return nil, &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: x.Spec.GitHub + " changed meanwhile: look again"}
	}
	if err != nil {
		return nil, err
	}
	s.Log.Info("user rejected", "user", o.GetName(), "github", x.Spec.GitHub, "by", ss.user.ID)
	return gen.RejectUser204Response{}, nil
}

// notSelf keeps an admin from locking themselves out (the admission policy does too, less clearly).
func notSelf(ss *session, id uuid.UUID) error {
	if ss.user.ID == id.String() {
		return &Problem{Status: http.StatusConflict, Code: gen.Conflict, Detail: "that's you: another admin has to change your state"}
	}
	return nil
}
