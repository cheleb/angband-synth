//go:build e2e

package e2e

import (
	nethttp "net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/google/uuid"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// An organization's owner onboards it, once an admin accepts (plans/organization-requests.md, step B; T172). Bob owns
// org-f on the fake GitHub, and isn't an Angband admin: Alice accepts him, he makes the App and installs it, and his
// agent works there. angband-api writes it for him with its own identity: the admission policy is tried as that one.
func TestOrganizationRequests(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake GitHub's manifest flow")
	}
	c := apiConnect(t)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	aliceTok, bobTok, carolTok := c.token(t, "e2e-alice", aliceID), c.token(t, "e2e-bob", bobID), c.token(t, "e2e-carol", carolID)
	const orgF, repo = "org-f", "org-f/angband-spike"
	clean := func() {
		_ = c.call(t, "DELETE", "/users/"+bobID+"/organizations/"+orgF, aliceTok, nil)
		forgetOrganization(t, orgF)
	}
	clean()
	t.Cleanup(clean)
	appName := "t172-" + strconv.FormatInt(time.Now().Unix(), 36)
	begin := gen.OrganizationStart{Owner: orgF, RedirectUrl: "http://127.0.0.1:1/created", SetupUrl: new("http://127.0.0.1:1/installed"), AppName: &appName}
	accept := func(t *testing.T, tok string) apiResp {
		t.Helper()
		return c.call(t, "PUT", "/organizations/"+orgF+"/approval", tok, gen.OrganizationApproval{User: uuid.MustParse(bobID)})
	}

	t.Run("T172a GitHub says who owns an organization, to its person only", func(t *testing.T) {
		role := func(who, tok, org string) (string, apiResp) {
			verifier, challenge := pkce()
			r := c.call(t, "POST", "/organizations/"+org+"/ownership", tok, gen.WebLoginRequest{State: strings.Repeat("s", 32), CodeChallenge: challenge})
			if r.code != nethttp.StatusOK {
				t.Fatalf("%s asks about %s: %s", who, org, r)
			}
			back := onGitHub(t, decode[gen.WebLogin](t, r).AuthorizationUrl, who, "")
			r = c.call(t, "POST", "/organizations/"+org+"/ownership/answer", tok, gen.WebTokenRequest{Code: back.Query().Get("code"), CodeVerifier: verifier})
			if r.code != nethttp.StatusOK {
				return "", r
			}
			return string(decode[gen.Ownership](t, r).Role), r
		}
		for what, x := range map[string][4]string{"Bob owns org-f": {"e2e-bob", bobTok, orgF, "owner"}, "Carol doesn't": {"e2e-carol", carolTok, orgF, "not_owner"},
			"org-g lets no app ask": {"e2e-bob", bobTok, "org-g", "unknown"}} {
			if got, r := role(x[0], x[1], x[2]); got != x[3] {
				t.Errorf("%s: %q (%s), want %s", what, got, r, x[3])
			}
		}
		if _, r := role("e2e-bob", carolTok, orgF); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob's GitHub account for Carol: %s, want 403", r)
		}
	})

	t.Run("T172b nobody onboards it before an admin accepts", func(t *testing.T) {
		if r := c.call(t, "POST", "/organizations", bobTok, begin); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob starts: %s, want 403", r)
		}
		if r := accept(t, bobTok); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob accepts himself: %s, want 403", r)
		}
		// Accepted, then withdrawn: over again.
		if r := accept(t, aliceTok); r.code != nethttp.StatusOK {
			t.Fatalf("Alice accepts: %s", r)
		}
		if r := c.call(t, "DELETE", "/organizations/"+orgF, aliceTok, nil); r.code != nethttp.StatusNoContent {
			t.Errorf("Alice withdraws: %s", r)
		}
		if r := c.call(t, "POST", "/organizations", bobTok, begin); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob starts after the withdrawal: %s, want 403", r)
		}
	})

	r := accept(t, aliceTok)
	if r.code != nethttp.StatusOK || decode[gen.Organization](t, r).State != gen.OrganizationStateApproved {
		t.Fatalf("Alice accepts Bob: %s", r)
	}
	if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.installationAccepted(t, orgF) == "False/AwaitingApp" }) {
		t.Errorf("angband-authz says %q, want False/AwaitingApp", E.installationAccepted(t, orgF))
	}

	t.Run("T172c angband-api itself may only complete what an admin accepted", func(t *testing.T) {
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + apiNS + ":angband-api", Groups: []string{"system:masters"}} // RBAC aside: the policy alone
		dyn, err := dynamic.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		installs := dyn.Resource(installationGVR)
		refused := func(what string, err error) {
			t.Helper()
			if !apierrors.IsForbidden(err) && !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "itself only completes") {
				t.Errorf("%s: %v, want the policy's refusal", what, err)
			}
		}
		_, err = installs.Create(bg(t), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": "org-t172", "labels": map[string]any{"angband.io/created-by": "angband-api"}},
			"spec":     map[string]any{"owner": "org-t172", "onboarder": bobID}}}, metav1.CreateOptions{DryRun: []string{"All"}})
		refused("an approval of its own", err)
		app := `"clientId":"Iv1.x","signer":{"transit":{"key":"github-app-e2e_org-f"}}`
		dry := func(p string) error {
			_, err := installs.Patch(bg(t), orgF, types.MergePatchType, []byte(p), metav1.PatchOptions{DryRun: []string{"All"}})
			return err
		}
		for what, p := range map[string]string{
			"a link":                       `{"spec":{"anthropic":"x"}}`,
			"another organization's key":   `{"spec":{"clientId":"Iv1.x","signer":{"transit":{"key":"github-app-e2e_org-b"}}}}`,
			"the App and its installation": `{"spec":{` + app + `,"installationId":"1"}}`,
			"the App and a label":          `{"metadata":{"labels":{"x":"v"}},"spec":{` + app + `}}`,
		} {
			refused(what, dry(p))
		}
		if err := dry(`{"spec":{` + app + `}}`); err != nil {
			t.Errorf("the control, its App alone: %v", err)
		}
		_, err = installs.Patch(bg(t), "org-b", types.MergePatchType, []byte(`{"spec":{"installationId":"1"}}`), metav1.PatchOptions{DryRun: []string{"All"}})
		if err == nil {
			t.Error("an operator's organization: changed")
		}
	})

	t.Run("T172d Bob makes the App and installs it, and his agent works there", func(t *testing.T) {
		if r := c.call(t, "POST", "/organizations", carolTok, begin); r.code != nethttp.StatusForbidden {
			t.Errorf("Carol starts on Bob's approval: %s, want 403", r)
		}
		r := c.call(t, "POST", "/organizations", bobTok, begin)
		if r.code != nethttp.StatusOK {
			t.Fatalf("Bob starts: %s", r)
		}
		m := decode[gen.OrganizationManifest](t, r)
		code := asOwnerOnGitHub(t, "POST", m.FormUrl, url.Values{"manifest": {m.Manifest}}).Query().Get("code")
		if r := c.call(t, "POST", "/organizations/org-f/app", carolTok, gen.OrganizationApp{Code: code, State: m.State}); r.code != nethttp.StatusForbidden {
			t.Errorf("Carol with Bob's code: %s, want 403", r)
		}
		r = c.call(t, "POST", "/organizations/org-f/app", bobTok, gen.OrganizationApp{Code: code, State: m.State})
		if r.code != nethttp.StatusCreated {
			t.Fatalf("Bob's App: %s", r)
		}
		o := decode[gen.Organization](t, r)
		if o.State != gen.OrganizationStateInstalling || o.InstallUrl == nil {
			t.Fatalf("after the App: %+v", o)
		}
		id := asOwnerOnGitHub(t, "GET", *o.InstallUrl, nil).Query().Get("installation_id")
		if r := c.call(t, "PUT", "/organizations/org-f/installation", bobTok, gen.OrganizationInstallation{InstallationId: id}); r.code != nethttp.StatusOK {
			t.Fatalf("the installation: %s", r)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.installationAccepted(t, orgF) == "True/Valid" }) {
			t.Fatalf("org-f's installation: %q, want True/Valid", E.installationAccepted(t, orgF))
		}
		l := decode[gen.OrganizationList](t, c.call(t, "GET", "/me/onboardings", bobTok, nil)).Organizations
		if len(l) != 1 || l[0].State != gen.OrganizationStateReady {
			t.Errorf("Bob's onboardings: %+v", l)
		}
		if r := c.call(t, "PUT", "/organizations/org-f/installation", bobTok, gen.OrganizationInstallation{InstallationId: "1"}); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob changes its installation: %s, want 403", r)
		}
		const name = "t172"
		bobNS := agent.UserNamespace(bobID)
		t.Cleanup(func() { agentDown(t, bobNS, name) })
		if r := bob.run(t, "", "up", repo, "--name", name, "--ttl", "10m"); r.code != 0 {
			t.Fatalf("up %s: %s", repo, r)
		}
		for target, want := range map[string]int{repo: 200, E.repo: 404} {
			if got := E.curlIn(t, bobNS, agent.PodName(name), `-H "Authorization: token $GH_TOKEN" https://api.github.com/repos/`+target).code; got != want {
				t.Errorf("the agent reads %s: %d, want %d", target, got, want)
			}
		}
	})
}
