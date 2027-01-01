package authz

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// Reasons of a GitHubInstallation's Accepted condition (plans/several-organizations.md, decision 3).
const (
	InstallationValid        = "Valid"
	InstallationDuplicate    = "Duplicate"    // its owner is the catalog's own installation's
	InstallationAwaitingApp  = "AwaitingApp"  // no App yet: its onboarder makes it (plans/organization-requests.md)
	InstallationNotInstalled = "NotInstalled" // no installationId yet
	InstallationNoSigner     = "NoSigner"     // no secret store in angband-authz to sign with its key
	InstallationNoCatalog    = "NoCatalog"    // no catalog, or no github-app secret in it: no API to ask
	InstallationNotFound     = "NotFound"     // the App has no such installation
	InstallationUnauthorized = "Unauthorized" // GitHub refused the App's JWT: the key isn't this App's
	InstallationWrongAccount = "WrongAccount" // the installation is another account's
	InstallationUnreachable  = "Unreachable"  // GitHub couldn't be asked; tried again later
)

// InstallationStore holds the GitHubInstallations as the informer has them, and which are accepted: Accepted=True for
// their current generation, as the elected replica wrote it. Every replica reads the same status.
type InstallationStore struct {
	mu sync.RWMutex
	m  map[string]installationObject
}

type installationObject struct {
	spec     v1alpha1.GitHubInstallationSpec
	accepted bool
}

func NewInstallationStore() *InstallationStore {
	return &InstallationStore{m: map[string]installationObject{}}
}

func installationFromUnstructured(u *unstructured.Unstructured) (v1alpha1.GitHubInstallation, error) {
	var obj v1alpha1.GitHubInstallation
	err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &obj)
	return obj, err
}

// Upsert reads an object; it says whether the accepted installations changed.
func (s *InstallationStore) Upsert(u *unstructured.Unstructured) bool {
	obj, err := installationFromUnstructured(u)
	if err != nil {
		return s.Delete(u.GetName())
	}
	o := installationObject{spec: obj.Spec}
	for _, c := range obj.Status.Conditions {
		if c.Type == "Accepted" && c.Status == metav1.ConditionTrue && c.ObservedGeneration == obj.Generation {
			o.accepted = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, had := s.m[u.GetName()]
	s.m[u.GetName()] = o
	return before.accepted != o.accepted || (o.accepted && (!had || before.spec != o.spec))
}

// Delete forgets an object; it says whether the accepted installations changed.
func (s *InstallationStore) Delete(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, had := s.m[name]
	delete(s.m, name)
	return had && before.accepted
}

// Accepted are the accepted installations, by owner (lower-cased).
func (s *InstallationStore) Accepted() map[string]Installation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]Installation{}
	for _, o := range s.m {
		if o.accepted {
			out[ownerKey(o.spec.Owner)] = Installation{Owner: o.spec.Owner, ClientID: o.spec.ClientID,
				InstallationID: o.spec.InstallationID, Key: o.spec.Signer.Transit.Key, Anthropic: o.spec.Anthropic, Google: o.spec.Google}
		}
	}
	return out
}

// Names are the objects' names.
func (s *InstallationStore) Names() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Sorted(maps.Keys(s.m))
}

// InstallationChecker writes each GitHubInstallation's Accepted condition (decision 3): it asks GitHub, as the
// object's App (a JWT signed with its Transit key), for the installation, and accepts it only when its account is the
// object's owner. Only the elected replica runs it.
type InstallationChecker struct {
	Dyn    dynamic.Interface
	Log    *slog.Logger
	Policy func() *Policy // the catalog (its github-app secrets' owners and API)
	Signer func(key string) AppSigner
	Client *http.Client
	Now    func() time.Time
}

// Check says whether an installation is accepted, and why not.
func (c *InstallationChecker) Check(ctx context.Context, spec v1alpha1.GitHubInstallationSpec) (ok bool, reason, msg string) {
	p := c.Policy()
	api := p.GitHubAPI()
	switch {
	case api == "":
		return false, InstallationNoCatalog, "no github-app secret in the catalog: no GitHub to ask"
	case p.catalogOwner(spec.Owner):
		return false, InstallationDuplicate, fmt.Sprintf("%s is the catalog's own installation: it needs no object", spec.Owner)
	case spec.ClientID == "":
		return false, InstallationAwaitingApp, fmt.Sprintf("no App yet: its onboarder makes it on %s", spec.Owner)
	case spec.InstallationID == "":
		return false, InstallationNotInstalled, fmt.Sprintf("no installationId yet: install the App on %s", spec.Owner)
	case c.Signer == nil:
		return false, InstallationNoSigner, "angband-authz has no secret store to sign with " + spec.Signer.Transit.Key
	}
	src := NewGitHubAppSource(spec.Owner, GitHubAppConfig{ClientID: spec.ClientID, Owner: spec.Owner,
		InstallationID: spec.InstallationID, APIURL: api}, c.Signer(spec.Signer.Transit.Key), c.Client, c.Log, 0)
	if c.Now != nil {
		src.now = c.Now
	}
	login, code, err := src.installationAccount(ctx)
	switch {
	case code == http.StatusNotFound:
		return false, InstallationNotFound, fmt.Sprintf("the App %s has no installation %s", spec.ClientID, spec.InstallationID)
	case code == http.StatusUnauthorized:
		return false, InstallationUnauthorized, fmt.Sprintf("GitHub refused the App's JWT: is %s the key of the App %s?", spec.Signer.Transit.Key, spec.ClientID)
	case err != nil:
		return false, InstallationUnreachable, err.Error()
	case !strings.EqualFold(login, spec.Owner):
		return false, InstallationWrongAccount, fmt.Sprintf("installation %s is %s's, not %s's", spec.InstallationID, login, spec.Owner)
	}
	return true, InstallationValid, fmt.Sprintf("installation %s of the App %s is %s's", spec.InstallationID, spec.ClientID, login)
}

// Sync checks one object and writes its status when it changed.
func (c *InstallationChecker) Sync(ctx context.Context, u *unstructured.Unstructured) {
	obj, err := installationFromUnstructured(u)
	ok, reason, msg := false, "Invalid", ""
	if err != nil {
		msg = err.Error()
	} else {
		ok, reason, msg = c.Check(ctx, obj.Spec)
	}
	writeAccepted(ctx, c.Dyn, v1alpha1.GitHubInstallationResource, "githubinstallation", "installation", u, ok, reason, msg, c.Now, c.Log)
}

// writeAccepted writes an object's status.conditions[Accepted], only when it changed (its own update doesn't loop).
// kind names it in the log, key its name.
func writeAccepted(ctx context.Context, dyn dynamic.Interface, gvr schema.GroupVersionResource, kind, key string,
	u *unstructured.Unstructured, ok bool, reason, msg string, now func() time.Time, log *slog.Logger) {
	status := map[bool]string{true: "True", false: "False"}[ok]
	cur := acceptedCondition(u)
	gen := u.GetGeneration()
	curGen, _ := cur["observedGeneration"].(int64)
	if cur["status"] == status && cur["reason"] == reason && cur["message"] == msg && curGen == gen {
		return
	}
	lastTransition := cur["lastTransitionTime"]
	if cur["status"] != status || lastTransition == nil {
		lastTransition = metav1.NewTime(now()).UTC().Format(time.RFC3339)
	}
	upd := u.DeepCopy()
	cond := map[string]any{"type": "Accepted", "status": status, "reason": reason, "message": msg,
		"observedGeneration": gen, "lastTransitionTime": lastTransition}
	if err := unstructured.SetNestedSlice(upd.Object, []any{cond}, "status", "conditions"); err != nil {
		log.Error(kind+" status", key, u.GetName(), "err", err)
		return
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := dyn.Resource(gvr).UpdateStatus(wctx, upd, metav1.UpdateOptions{}); err != nil {
		log.Warn(kind+" status not written", key, u.GetName(), "err", err)
		return
	}
	log.Info(kind+" status", key, u.GetName(), "accepted", status, "reason", reason, "message", msg)
}

// installationAccount is GET /app/installations/{id}, as the App: the installation's account's login. code is GitHub's
// HTTP status when it answered with an error.
func (g *GitHubAppSource) installationAccount(ctx context.Context) (login string, code int, err error) {
	jwt, _, err := g.appJWT(ctx)
	if err != nil {
		return "", 0, fmt.Errorf("signing the App JWT: %w", err)
	}
	url := strings.TrimSuffix(g.cfg.APIURL, "/") + "/app/installations/" + g.cfg.InstallationID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("authorization", "Bearer "+jwt)
	req.Header.Set("accept", "application/vnd.github+json")
	req.Header.Set("x-github-api-version", "2022-11-28")
	req.Header.Set("user-agent", "angband-authz")
	resp, err := g.client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("installation: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		return "", resp.StatusCode, fmt.Errorf("installation: HTTP %d: %.200s", resp.StatusCode, e.Message)
	}
	var in struct {
		Account struct {
			Login string `json:"login"`
		} `json:"account"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Account.Login == "" {
		return "", resp.StatusCode, fmt.Errorf("installation: malformed response")
	}
	return in.Account.Login, resp.StatusCode, nil
}
