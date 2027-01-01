package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	authzv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/store"
)

// Onboarding an organization (plans/several-organizations.md, step 14e, decisions 11 and 12): GitHub's App manifest
// flow. Angband describes the App; an owner of the organization confirms it on GitHub; angband-api exchanges GitHub's
// one-time code for the App, imports its key into the store's Transit engine at once and keeps nothing else; then the
// App is installed, and angband-authz checks the installation. The GitHubInstallation is written as the admin
// (impersonation): Kubernetes' RBAC says who is one, and an admission policy what the API may write
// (angband-api-installations): only objects it created, whose owner, App and key never change. Or the owner does it
// alone, once an admin accepted them (approval.go).

// Onboarding is how organizations are onboarded here; nil where the API can't keep an App's key.
type Onboarding struct {
	// KeyPrefix names an organization's key in Transit: github-app-<env>_, then the owner lower-cased (decision 9).
	KeyPrefix string
	// Keys imports a key into Transit, as a new key only, and deletes a removed organization's.
	Keys KeyKeeper
	// Homepage is the App's homepage on GitHub: the web UI's address, or the API's.
	Homepage string
}

// KeyKeeper is the store's Transit engine (store.Client): a key goes in, and can be deleted; it is never read.
type KeyKeeper interface {
	ImportKey(ctx context.Context, name string, privateKeyPEM []byte) (fingerprint string, err error)
	DeleteKey(ctx context.Context, name string) error
}

// Labels and annotations of the objects the API writes.
const (
	createdByLabel  = "angband.io/created-by"
	appURLAnno      = "angband.io/app-url"
	onboardedByAnno = "angband.io/onboarded-by"
	statePrefix     = "angorg1."
	stateTTL        = time.Hour
)

// manifestPermissions are what Angband's App asks for (docs/onboard-organization.md, step 1): no Workflows, on purpose.
var manifestPermissions = map[string]string{"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read"}

var (
	ownerRE        = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	installationRE = regexp.MustCompile(`^[0-9]{1,20}$`)
	dnsLabelRE     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func noOnboarding() error {
	return &Problem{Status: http.StatusNotImplemented, Code: gen.NotImplemented, Detail: "onboarding organizations isn't on here: api.organizations.enabled, in the chart's values"}
}

// mayOnboard says whether the caller is an Angband admin for organizations: Kubernetes' RBAC is who knows. Off
// (api.organizations.enabled false), it says so first: the chart then gives admins no right on GitHubInstallations,
// and a 403 would send them looking at who they are.
func (s *Server) mayOnboard(ctx context.Context) error {
	if s.Onboarding == nil {
		return noOnboarding()
	}
	r, err := sessionOf(ctx).agents.KC.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authzv1.SelfSubjectAccessReview{
		Spec: authzv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authzv1.ResourceAttributes{
			Group: v1alpha1.GroupVersion.Group, Resource: v1alpha1.GitHubInstallationResource.Resource, Verb: "create"}}}, metav1.CreateOptions{})
	if err != nil {
		s.Log.Error("organizations: who may onboard", "err", err)
		return unavailable("angband-api can't tell whether you're an admin: try again")
	}
	if !r.Status.Allowed {
		return forbidden("only an Angband admin manages organizations")
	}
	return nil
}

// asAdmin writes GitHubInstallations as the caller.
func asAdmin(ctx context.Context) dynamic.ResourceInterface {
	return sessionOf(ctx).agents.Dyn.Resource(v1alpha1.GitHubInstallationResource)
}

// orgState is the onboarding's state, signed by the API: who started it, for which organization, until when. Its
// prefix keeps it from ever being taken for a token.
type orgState struct {
	Owner   string `json:"o"` // lower-cased
	User    string `json:"u"`
	Expires int64  `json:"e"`
	Nonce   string `json:"n"`
}

func (t *Tokens) signState(st orgState) string {
	payload, _ := json.Marshal(st)
	signed := statePrefix + base64.RawURLEncoding.EncodeToString(payload)
	return signed + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(t.key, []byte(signed)))
}

func (t *Tokens) verifyState(s string) (orgState, bool) {
	rest, ok := strings.CutPrefix(s, statePrefix)
	if !ok {
		return orgState{}, false
	}
	p64, s64, ok := strings.Cut(rest, ".")
	if !ok {
		return orgState{}, false
	}
	sig, err := b64.DecodeString(s64)
	if err != nil || !ed25519.Verify(t.key.Public().(ed25519.PublicKey), []byte(statePrefix+p64), sig) {
		return orgState{}, false
	}
	payload, err := b64.DecodeString(p64)
	var st orgState
	if err != nil || json.Unmarshal(payload, &st) != nil || !t.now().Before(time.Unix(st.Expires, 0)) {
		return orgState{}, false
	}
	return st, true
}

// browserURL is where GitHub may send the browser back: https, or http on the loopback (a command line's).
func browserURL(field, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", invalid("%s: an absolute URL", field)
	}
	switch h := u.Hostname(); {
	case u.Scheme == "https":
	case u.Scheme == "http" && (h == "localhost" || net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback()):
	default:
		return "", invalid("%s: https, or http on the loopback", field)
	}
	return u.String(), nil
}

// known is what already names an organization: the GitHubInstallation objects (by name), and, from a catalog with an
// installation of its own (before step 17, kept for one release), the catalog's. Nil catalog without a catalog to read.
func (s *Server) known(ctx context.Context) (catalog *agent.Installations, objs []v1alpha1.GitHubInstallation, err error) {
	if s.Catalog != nil {
		if catalog, err = s.installations(ctx); err != nil {
			return nil, nil, err
		}
	}
	l, err := s.OwnDyn.Resource(v1alpha1.GitHubInstallationResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		s.Log.Warn("organizations: the GitHub installations not read", "err", err)
		return nil, nil, unavailable("angband-api can't read the organizations: try again, or tell an admin")
	}
	objs = make([]v1alpha1.GitHubInstallation, len(l.Items))
	for i := range l.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(l.Items[i].Object, &objs[i]); err != nil {
			return nil, nil, unavailable("angband-api can't read the organizations: try again, or tell an admin")
		}
	}
	slices.SortFunc(objs, func(a, b v1alpha1.GitHubInstallation) int { return strings.Compare(a.Name, b.Name) })
	return catalog, objs, nil
}

// linkables are what an organization may be linked to, by name.
type linkables struct {
	anthropic map[string]gen.AnthropicOrganization
	google    map[string]gen.GoogleCloudProject
}

func (s *Server) linkables(ctx context.Context) (l linkables, err error) {
	if l.anthropic, err = s.anthropicStates(ctx); err != nil {
		return l, err
	}
	l.google, err = s.googleStates(ctx)
	return l, err
}

// organizationOf is an object as the API says it, with its links to one of these (by name).
func organizationOf(o *v1alpha1.GitHubInstallation, to linkables) gen.Organization {
	managed := o.Labels[createdByLabel] == "angband-api"
	org := gen.Organization{Owner: o.Spec.Owner, Managed: managed, Anthropic: linkOf(o.Spec.Anthropic, to.anthropic),
		Google: googleLinkOf(o.Spec.Google, to.google)}
	if o.Spec.ClientID != "" {
		org.App = ptr(o.Spec.ClientID)
	}
	if o.Spec.InstallationID != "" {
		org.InstallationId = ptr(o.Spec.InstallationID)
	}
	c := meta.FindStatusCondition(o.Status.Conditions, "Accepted")
	if id, err := uuid.Parse(o.Spec.Onboarder); err == nil {
		org.Onboarder = &id
	}
	if isApproval(o) {
		org.ExpiresAt = ptr(approvalEnds(o).UTC())
	}
	switch {
	case isApproval(o) && time.Now().Before(approvalEnds(o)):
		org.State = gen.OrganizationStateApproved
	case isApproval(o):
		org.State = gen.OrganizationStateExpired
	case o.Spec.InstallationID == "":
		org.State = gen.OrganizationStateInstalling
	case c == nil || c.ObservedGeneration != o.Generation:
		org.State = gen.OrganizationStateChecking
	case c.Status == metav1.ConditionTrue:
		org.State = gen.OrganizationStateReady
	default:
		org.State, org.Detail = gen.OrganizationStateRefused, ptr(c.Reason+": "+c.Message)
	}
	if u := o.Annotations[appURLAnno]; managed && org.State != gen.OrganizationStateReady && strings.HasPrefix(u, "https://") {
		org.InstallUrl = ptr(strings.TrimSuffix(u, "/") + "/installations/new")
	}
	return org
}

// ListOrganizations is every organization Angband works in.
func (s *Server) ListOrganizations(ctx context.Context, _ gen.ListOrganizationsRequestObject) (gen.ListOrganizationsResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	catalog, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	out := gen.ListOrganizations200JSONResponse{Organizations: []gen.Organization{}}
	to, err := s.linkables(ctx)
	if err != nil {
		return nil, err
	}
	for _, o := range catalogOwners(catalog) {
		out.Organizations = append(out.Organizations, gen.Organization{Owner: o, Managed: false, State: gen.OrganizationStateReady,
			Detail: ptr(catalogDetail(catalog))})
	}
	for i := range objs {
		out.Organizations = append(out.Organizations, organizationOf(&objs[i], to))
	}
	return out, nil
}

// ListOwners is what any user may choose a repository's owner from: the organizations a start isn't refused for
// (NotInstalled, mayWorkIn), by name.
func (s *Server) ListOwners(ctx context.Context, _ gen.ListOwnersRequestObject) (gen.ListOwnersResponseObject, error) {
	out := gen.ListOwners200JSONResponse{Owners: []string{}, Others: true}
	if s.Catalog == nil {
		return out, nil
	}
	catalog, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	out.Others = catalog.AnyOwner()
	out.Owners = append(out.Owners, catalogOwners(catalog)...)
	for i := range objs {
		if o := &objs[i]; catalog.NotInstalled(o.Name) == nil && !slices.Contains(catalogOwners(catalog), o.Name) {
			out.Owners = append(out.Owners, o.Spec.Owner)
		}
	}
	u := sessionOf(ctx).user
	out.Owners = slices.DeleteFunc(out.Owners, func(o string) bool { return mayWorkIn(u, o) != nil })
	slices.SortFunc(out.Owners, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out, nil
}

// catalogOwners are the owners a catalog's own installations name: none since step 17.
func catalogOwners(in *agent.Installations) []string {
	if in == nil {
		return nil
	}
	return in.Catalog
}

// catalogDetail says what an old catalog's own organization is (step 17: until the catalog is re-rendered).
func catalogDetail(in *agent.Installations) string {
	claude := "and the catalog's Anthropic organization"
	if in.LinkedOnly {
		claude = "with no Anthropic organization"
	}
	return "the catalog's own installation, " + claude + ": an old catalog, until an operator re-renders it (docs/installation.md, part AA)"
}

// taken refuses an organization Angband works in already.
func taken(owner string, catalog *agent.Installations, objs []v1alpha1.GitHubInstallation) error {
	o := strings.ToLower(owner)
	if slices.Contains(catalogOwners(catalog), o) {
		return conflict("Angband works in %s already: it's the catalog's own installation", owner)
	}
	for _, x := range objs {
		if x.Name == o {
			return conflict("Angband knows %s already: remove it first, to onboard it again", owner)
		}
	}
	return nil
}

// StartOrganization describes the App for GitHub, and signs the onboarding's state.
func (s *Server) StartOrganization(ctx context.Context, req gen.StartOrganizationRequestObject) (gen.StartOrganizationResponseObject, error) {
	b := req.Body
	if b == nil || !ownerRE.MatchString(b.Owner) {
		return nil, invalid("owner: a GitHub organization's login")
	}
	approved, err := s.approval(ctx, b.Owner)
	if err != nil {
		return nil, err
	}
	expires := s.Tokens.now().Add(stateTTL)
	if approved == nil {
		if err := s.mayOnboard(ctx); err != nil {
			return nil, err
		}
	} else if ends := approvalEnds(approved); ends.Before(expires) {
		expires = ends
	}
	redirect, err := browserURL("redirectUrl", b.RedirectUrl)
	if err != nil {
		return nil, err
	}
	manifest := map[string]any{
		"url":                      s.Onboarding.Homepage,
		"hook_attributes":          map[string]any{"url": s.Onboarding.Homepage, "active": false},
		"redirect_url":             redirect,
		"public":                   false,
		"default_permissions":      manifestPermissions,
		"default_events":           []string{},
		"request_oauth_on_install": false,
		"setup_on_update":          false,
		"description":              "Angband's agents and runs reach this organization's repositories through this App, never holding its key.",
	}
	if b.SetupUrl != nil {
		setup, err := browserURL("setupUrl", *b.SetupUrl)
		if err != nil {
			return nil, err
		}
		manifest["setup_url"] = setup
	}
	name := strings.TrimRight(("angband-" + strings.ToLower(b.Owner))[:min(len(b.Owner)+8, 34)], "-")
	if b.AppName != nil {
		name = strings.TrimSpace(*b.AppName)
	}
	if name == "" || len(name) > 34 {
		return nil, invalid("appName: 1 to 34 characters")
	}
	manifest["name"] = name
	catalog, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	if approved == nil {
		if err := taken(b.Owner, catalog, objs); err != nil {
			return nil, err
		}
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	state := s.Tokens.signState(orgState{Owner: strings.ToLower(b.Owner), User: sessionOf(ctx).user.ID,
		Expires: expires.Unix(), Nonce: base64.RawURLEncoding.EncodeToString(nonce)})
	m, _ := json.Marshal(manifest)
	gh := s.Config.Get().GitHub
	s.Log.Info("organization: onboarding started", "owner", b.Owner, "by", sessionOf(ctx).user.ID, "app", name)
	return gen.StartOrganization200JSONResponse{
		FormUrl:  gh.URL + "/organizations/" + url.PathEscape(b.Owner) + "/settings/apps/new?" + url.Values{"state": {state}}.Encode(),
		Manifest: string(m), State: state}, nil
}

// FinishOrganizationApp exchanges GitHub's code for the App, keeps its key in the store, and writes the organization.
func (s *Server) FinishOrganizationApp(ctx context.Context, req gen.FinishOrganizationAppRequestObject) (gen.FinishOrganizationAppResponseObject, error) {
	approved, err := s.approval(ctx, req.Owner)
	if err != nil {
		return nil, err
	}
	if approved == nil {
		if err := s.mayOnboard(ctx); err != nil {
			return nil, err
		}
	}
	b := req.Body
	if b == nil || b.Code == "" || len(b.Code) > 256 {
		return nil, invalid("code: what GitHub gave the browser")
	}
	owner := strings.ToLower(req.Owner)
	st, ok := s.Tokens.verifyState(b.State)
	if !ok || st.Owner != owner || st.User != sessionOf(ctx).user.ID {
		return nil, &Problem{Status: http.StatusBadRequest, Code: gen.LoginExpired, Detail: "this onboarding is over, or isn't yours: start again"}
	}
	catalog, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	if approved == nil {
		if err := taken(req.Owner, catalog, objs); err != nil {
			return nil, err
		}
	}
	app, err := s.GitHub.ConvertManifest(ctx, s.Config.Get().GitHub, b.Code)
	var refused CodeError
	switch {
	case errors.As(err, &refused):
		return nil, &Problem{Status: http.StatusBadRequest, Code: gen.LoginExpired, Detail: "GitHub refused the code: used already, or over an hour old. Start again"}
	case err != nil:
		s.Log.Error("organization: the manifest's conversion", "owner", owner, "err", err)
		return nil, unavailable("GitHub didn't answer: try again within the hour")
	}
	pem := []byte(app.PEM)
	app.PEM = ""
	defer clear(pem)
	if strings.ToLower(app.Owner.Login) != owner {
		s.Log.Warn("organization: the App was created on another account", "want", owner, "got", app.Owner.Login, "app", app.ClientID)
		return nil, conflict("GitHub created the App on %s, not %s: delete it there (%s), and start again from %s's settings", app.Owner.Login, req.Owner, app.HTMLURL, req.Owner)
	}
	if _, err := store.ParseRSAPrivateKey(pem); err != nil {
		s.Log.Error("organization: GitHub's key", "owner", owner, "err", err)
		return nil, unavailable("GitHub's key for the App isn't one Angband can use")
	}
	key := s.Onboarding.KeyPrefix + owner
	if approved != nil {
		return s.keepApprovedApp(ctx, approved, app, key, pem)
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "GitHubInstallation",
		"metadata": map[string]any{"name": owner,
			"labels":      map[string]any{createdByLabel: "angband-api"},
			"annotations": map[string]any{appURLAnno: app.HTMLURL, onboardedByAnno: sessionOf(ctx).user.ID}},
		"spec": map[string]any{"owner": app.Owner.Login, "clientId": app.ClientID,
			"signer": map[string]any{"transit": map[string]any{"key": key}}},
	}}
	// The object first: it claims the name, so two admins at once make one. Without an installation, nothing signs yet.
	created, err := asAdmin(ctx).Create(ctx, obj, metav1.CreateOptions{})
	switch {
	case apierrors.IsAlreadyExists(err):
		return nil, conflict("Angband knows %s already: remove it first, to onboard it again", req.Owner)
	case err != nil:
		return nil, s.orgFailure("create", owner, err)
	}
	fp, err := s.Onboarding.Keys.ImportKey(ctx, key, pem)
	if err != nil {
		if derr := asAdmin(ctx).Delete(ctx, owner, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr(created.GetUID())}}); derr != nil && !apierrors.IsNotFound(derr) {
			s.Log.Error("organization: the object left without its key", "owner", owner, "err", derr)
		}
		if errors.Is(err, store.ErrKeyExists) {
			s.Log.Warn("organization: a key of that name is in the store", "owner", owner, "key", key)
			return nil, conflict("the secret store has a key named %s already: an admin deletes it on the organization's page in the web UI (or an operator: scripts/store.sh delete-app-key), then start again", key)
		}
		s.Log.Error("organization: the App's key into the store", "owner", owner, "key", key, "err", err)
		return nil, unavailable("the secret store didn't take the App's key: start again, or tell an admin")
	}
	s.Log.Info("organization: App kept", "owner", app.Owner.Login, "app", app.ClientID, "key", key, "fingerprint", fp, "by", sessionOf(ctx).user.ID)
	var o v1alpha1.GitHubInstallation
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(created.Object, &o); err != nil {
		return nil, s.orgFailure("read", owner, err)
	}
	return gen.FinishOrganizationApp201JSONResponse(organizationOf(&o, linkables{})), nil
}

// keepApprovedApp keeps the App an approval's onboarder made: its key into the store, then the object says which App it
// is. The key first: the store takes a name once, so of two Apps made at once only one is kept, and an object never
// names a key that isn't there.
func (s *Server) keepApprovedApp(ctx context.Context, approved *v1alpha1.GitHubInstallation, app CreatedApp, key string, pem []byte) (gen.FinishOrganizationAppResponseObject, error) {
	owner := approved.Name
	fp, err := s.Onboarding.Keys.ImportKey(ctx, key, pem)
	switch {
	case errors.Is(err, store.ErrKeyExists):
		s.Log.Warn("organization: a key of that name is in the store", "owner", owner, "key", key)
		return nil, conflict("the secret store has a key for %s already: tell an admin (they remove the organization, then delete its key on its page in the web UI, and accept you again), delete the App on GitHub (%s), then start again", app.Owner.Login, app.HTMLURL)
	case err != nil:
		s.Log.Error("organization: the App's key into the store", "owner", owner, "key", key, "err", err)
		return nil, unavailable("the secret store didn't take the App's key: start again, or tell an admin")
	}
	o, err := s.complete(ctx, approved, map[string]any{
		"metadata": map[string]any{"annotations": map[string]any{appURLAnno: app.HTMLURL}},
		"spec":     map[string]any{"clientId": app.ClientID, "signer": map[string]any{"transit": map[string]any{"key": key}}}})
	if err != nil {
		s.Log.Error("organization: the App not written, its key left in the store: an admin deletes it", "owner", owner, "key", key, "err", err)
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			return nil, conflict("the approval for %s was withdrawn meanwhile: tell an admin, and delete the App on GitHub (%s)", app.Owner.Login, app.HTMLURL)
		}
		return nil, s.orgFailure("complete", owner, err)
	}
	s.Log.Info("organization: App kept", "owner", app.Owner.Login, "app", app.ClientID, "key", key, "fingerprint", fp, "by", sessionOf(ctx).user.ID)
	return gen.FinishOrganizationApp201JSONResponse(onboardingOf(o)), nil
}

// managedOne is an organization this API onboarded, read as the admin.
func (s *Server) managedOne(ctx context.Context, owner string) (*v1alpha1.GitHubInstallation, error) {
	u, err := asAdmin(ctx).Get(ctx, strings.ToLower(owner), metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: fmt.Sprintf("Angband doesn't know %s", owner)}
	case err != nil:
		return nil, s.orgFailure("read", owner, err)
	}
	var o v1alpha1.GitHubInstallation
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &o); err != nil {
		return nil, s.orgFailure("read", owner, err)
	}
	if o.Labels[createdByLabel] != "angband-api" {
		return nil, conflict("%s wasn't onboarded here: an operator changes it by hand", owner)
	}
	return &o, nil
}

// SetOrganizationInstallation records the installation GitHub named; angband-authz checks it.
func (s *Server) SetOrganizationInstallation(ctx context.Context, req gen.SetOrganizationInstallationRequestObject) (gen.SetOrganizationInstallationResponseObject, error) {
	if req.Body == nil || !installationRE.MatchString(req.Body.InstallationId) {
		return nil, invalid("installationId: GitHub's number")
	}
	// Its onboarder says it once; the same again is GitHub's page opened again. Another one is an admin's to set.
	mine, err := s.onboarding(ctx, req.Owner)
	switch {
	case err != nil:
		return nil, err
	case mine != nil && isApproval(mine):
		return nil, conflict("%s has no App yet: make it first", req.Owner)
	case mine != nil && mine.Spec.InstallationID == "":
		out, err := s.complete(ctx, mine, map[string]any{"spec": map[string]any{"installationId": req.Body.InstallationId}})
		if err != nil {
			if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
				return nil, conflict("%s changed meanwhile: try again", req.Owner)
			}
			return nil, s.orgFailure("complete", req.Owner, err)
		}
		s.Log.Info("organization: installation set", "owner", mine.Spec.Owner, "installation", req.Body.InstallationId, "by", sessionOf(ctx).user.ID)
		return gen.SetOrganizationInstallation200JSONResponse(onboardingOf(out)), nil
	case mine != nil && mine.Spec.InstallationID == req.Body.InstallationId:
		return gen.SetOrganizationInstallation200JSONResponse(onboardingOf(mine)), nil
	}
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	o, err := s.managedOne(ctx, req.Owner)
	if err != nil {
		return nil, err
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": o.ResourceVersion},
		"spec": map[string]any{"installationId": req.Body.InstallationId}})
	u, err := asAdmin(ctx).Patch(ctx, o.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsConflict(err) {
			return nil, conflict("%s changed meanwhile: try again", req.Owner)
		}
		return nil, s.orgFailure("update", req.Owner, err)
	}
	var out v1alpha1.GitHubInstallation
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &out); err != nil {
		return nil, s.orgFailure("read", req.Owner, err)
	}
	s.Log.Info("organization: installation set", "owner", o.Spec.Owner, "installation", req.Body.InstallationId, "by", sessionOf(ctx).user.ID)
	to, err := s.linkables(ctx)
	if err != nil {
		return nil, err
	}
	return gen.SetOrganizationInstallation200JSONResponse(organizationOf(&out, to)), nil
}

// RemoveOrganization deletes an organization this API onboarded. Its key stays: DeleteOrganizationKey deletes it.
func (s *Server) RemoveOrganization(ctx context.Context, req gen.RemoveOrganizationRequestObject) (gen.RemoveOrganizationResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	o, err := s.managedOne(ctx, req.Owner)
	if err != nil {
		return nil, err
	}
	if isApproval(o) {
		if err := s.withdraw(ctx, o); err != nil {
			return nil, err
		}
		return gen.RemoveOrganization204Response{}, nil
	}
	if err := asAdmin(ctx).Delete(ctx, o.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr(o.UID)}}); err != nil && !apierrors.IsNotFound(err) {
		return nil, s.orgFailure("delete", req.Owner, err)
	}
	s.Log.Info("organization: removed", "owner", o.Spec.Owner, "key", o.Spec.Signer.Transit.Key, "by", sessionOf(ctx).user.ID)
	return gen.RemoveOrganization204Response{}, nil
}

// DeleteOrganizationKey deletes the key of an organization's App, once Angband doesn't know the organization any more:
// after RemoveOrganization, or a leftover of an onboarding that failed. An App of that name made again has a new key.
func (s *Server) DeleteOrganizationKey(ctx context.Context, req gen.DeleteOrganizationKeyRequestObject) (gen.DeleteOrganizationKeyResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	if !ownerRE.MatchString(req.Owner) {
		return nil, invalid("owner: a GitHub organization's name")
	}
	name := strings.ToLower(req.Owner)
	key := s.Onboarding.KeyPrefix + name
	// Read from Kubernetes now: an object that just appeared counts. An approval does too, though it names no key yet:
	// its onboarder may be making the App now.
	_, objs, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		if o.Name == name || o.Spec.Signer.Transit.Key == key {
			return nil, conflict("%s is still in Angband: remove it first, then its key", o.Spec.Owner)
		}
	}
	switch err := s.Onboarding.Keys.DeleteKey(ctx, key); {
	case errors.Is(err, store.ErrNoKey):
		return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: fmt.Sprintf("the secret store has no key for %s", req.Owner)}
	case errors.Is(err, store.ErrForbidden):
		s.Log.Error("organization: the store doesn't let the API delete a key: scripts/store.sh setup", "owner", name, "key", key, "err", err)
		return nil, unavailable("the secret store doesn't let Angband delete keys yet: an operator runs scripts/store.sh setup again")
	case err != nil:
		s.Log.Error("organization: deleting the App's key", "owner", name, "key", key, "err", err)
		return nil, unavailable("the secret store didn't delete the App's key: try again")
	}
	s.Log.Info("organization: App's key deleted", "owner", name, "key", key, "by", sessionOf(ctx).user.ID)
	return gen.DeleteOrganizationKey204Response{}, nil
}

// orgFailure is Kubernetes refusing the admin, or failing: a refusal is the admission policy's, said as it is.
func (s *Server) orgFailure(op, owner string, err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
		s.Log.Warn("organization: refused", "op", op, "owner", owner, "err", err)
		return forbidden("%s", err.Error())
	}
	s.Log.Error("organization", "op", op, "owner", owner, "err", err)
	return &Problem{Status: http.StatusInternalServerError, Code: gen.Internal, Detail: "angband-api failed: see its logs"}
}

// Linking an organization to an Anthropic organization (plans/anthropic-organizations.md, step 16c, decision 6): an
// admin, as themselves, on any GitHubInstallation, onboarded here or by an operator; the admission policy lets them
// change spec.anthropic and nothing else there. Only to an Anthropic organization that trusts this cluster: an admin
// or an operator adds those (step 17e), after its own admins set up its federation rule.

// anthropicOf is an AnthropicOrganization as the API says it, with the organizations linked to it.
func anthropicOf(o *v1alpha1.AnthropicOrganization, linkedBy []string) gen.AnthropicOrganization {
	out := gen.AnthropicOrganization{Name: o.Name, Managed: o.Labels[createdByLabel] == "angband-api", LinkedBy: append([]string{}, linkedBy...)}
	switch c := meta.FindStatusCondition(o.Status.Conditions, "Accepted"); {
	case c == nil || c.ObservedGeneration != o.Generation:
		out.State = gen.AnthropicOrganizationStateChecking
	case c.Status == metav1.ConditionTrue:
		out.State = gen.AnthropicOrganizationStateReady
	default:
		out.State, out.Detail = gen.AnthropicOrganizationStateRefused, ptr(c.Reason+": "+c.Message)
	}
	return out
}

// anthropicStates are the Anthropic organizations, by name.
func (s *Server) anthropicStates(ctx context.Context) (map[string]gen.AnthropicOrganization, error) {
	objs, err := s.anthropicOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]gen.AnthropicOrganization{}
	for i := range objs {
		out[objs[i].Name] = anthropicOf(&objs[i], nil)
	}
	return out, nil
}

// linkOf is an object's link as the API says it.
func linkOf(name string, anth map[string]gen.AnthropicOrganization) *gen.AnthropicLink {
	if name == "" {
		return &gen.AnthropicLink{State: gen.AnthropicLinkStateNone}
	}
	a, ok := anth[name]
	if !ok {
		return &gen.AnthropicLink{Name: ptr(name), State: gen.AnthropicLinkStateMissing}
	}
	return &gen.AnthropicLink{Name: ptr(name), State: gen.AnthropicLinkState(a.State), Detail: a.Detail}
}

// ListAnthropicOrganizations is every Anthropic organization an organization may be linked to: names and states.
func (s *Server) ListAnthropicOrganizations(ctx context.Context, _ gen.ListAnthropicOrganizationsRequestObject) (gen.ListAnthropicOrganizationsResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	objs, err := s.anthropicOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.links(ctx, anthropicLink)
	if err != nil {
		return nil, err
	}
	out := gen.ListAnthropicOrganizations200JSONResponse{AnthropicOrganizations: []gen.AnthropicOrganization{}}
	for i := range objs {
		out.AnthropicOrganizations = append(out.AnthropicOrganizations, anthropicOf(&objs[i], links[objs[i].Name]))
	}
	return out, nil
}

// SetOrganizationAnthropic links an organization to an Anthropic organization that is ready, or to none.
func (s *Server) SetOrganizationAnthropic(ctx context.Context, req gen.SetOrganizationAnthropicRequestObject) (gen.SetOrganizationAnthropicResponseObject, error) {
	if err := s.mayOnboard(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("name: an Anthropic organization's, or null")
	}
	name := ""
	if req.Body.Name != nil {
		name = *req.Body.Name
	}
	if name != "" && !dnsLabelRE.MatchString(name) {
		return nil, invalid("name: an Anthropic organization's, or null")
	}
	to, err := s.linkables(ctx)
	if err != nil {
		return nil, err
	}
	if a, ok := to.anthropic[name]; name != "" && (!ok || a.State != gen.AnthropicOrganizationStateReady) {
		if !ok {
			return nil, conflict("Angband knows no Anthropic organization %s: an admin adds it, once it trusts this cluster", name)
		}
		return nil, conflict("the Anthropic organization %s isn't ready (%s): it must trust this cluster first", name, a.State)
	}
	out, err := s.setLink(ctx, req.Owner, "anthropic", name)
	if err != nil {
		return nil, err
	}
	return gen.SetOrganizationAnthropic200JSONResponse(organizationOf(out, to)), nil
}

// setLink writes one of an organization's links, spec.anthropic or spec.google, and nothing else, as the admin; "" for none.
func (s *Server) setLink(ctx context.Context, owner, field, name string) (*v1alpha1.GitHubInstallation, error) {
	catalog, _, err := s.known(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(catalogOwners(catalog), strings.ToLower(owner)) {
		return nil, conflict("%s is the catalog's own installation: an operator makes it a GitHubInstallation first (docs/installation.md, part AA)", owner)
	}
	u, err := asAdmin(ctx).Get(ctx, strings.ToLower(owner), metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: fmt.Sprintf("Angband doesn't know %s", owner)}
	case err != nil:
		return nil, s.orgFailure("read", owner, err)
	}
	var link any
	if name != "" {
		link = name
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": u.GetResourceVersion()},
		"spec": map[string]any{field: link}})
	if u, err = asAdmin(ctx).Patch(ctx, u.GetName(), types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		if apierrors.IsConflict(err) {
			return nil, conflict("%s changed meanwhile: try again", owner)
		}
		return nil, s.orgFailure("update", owner, err)
	}
	var out v1alpha1.GitHubInstallation
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &out); err != nil {
		return nil, s.orgFailure("read", owner, err)
	}
	s.Log.Info("organization: link set", "owner", out.Spec.Owner, "link", field, "to", name, "by", sessionOf(ctx).user.ID) // to "": none
	return &out, nil
}
