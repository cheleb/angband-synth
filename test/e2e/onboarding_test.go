//go:build e2e

package e2e

import (
	"fmt"
	"io"
	nethttp "net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// An organization onboarded through angband-api (plans/several-organizations.md, step 14e; T148). The fake GitHub has
// org-c, which Angband isn't installed on (FAKE_ACCOUNTS): Alice, an admin, has GitHub make Angband's App there from
// the API's manifest, the API keeps its key in the store and writes the GitHubInstallation, she installs the App and
// says where; angband-authz accepts it, and her agent on org-c's repository works. The browser is the test: it posts
// the form and follows GitHub's links itself, as the owner's GitHub session (the fake's PAT).
func TestOnboarding(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake GitHub's manifest flow")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	aliceTok, bobTok := c.token(t, "e2e-alice", aliceID), c.token(t, "e2e-bob", bobID)
	aliceNS := agent.UserNamespace(aliceID)
	const orgC, repo = "org-c", "org-c/angband-spike"
	forgetOrganization(t, orgC)
	t.Cleanup(func() { forgetOrganization(t, orgC) })
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b") // one made by hand, which the API leaves alone
	browser := asOwnerOnGitHub

	var start gen.OrganizationManifest
	appName := "t148-" + strconv.FormatInt(time.Now().Unix(), 36) // the fake keeps the Apps it made for its lifetime
	t.Run("T148a only an admin starts one, on an organization Angband isn't in", func(t *testing.T) {
		body := gen.OrganizationStart{Owner: orgC, RedirectUrl: "http://127.0.0.1:1/created", SetupUrl: new("http://127.0.0.1:1/installed"), AppName: &appName}
		if r := c.call(t, "POST", "/organizations", bobTok, body); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob: %s, want 403", r)
		}
		if r := c.call(t, "POST", "/organizations", aliceTok, gen.OrganizationStart{Owner: "org-b", RedirectUrl: body.RedirectUrl}); r.code != nethttp.StatusConflict {
			t.Errorf("org-b, already in: %s, want 409", r)
		}
		r := c.call(t, "POST", "/organizations", aliceTok, body)
		if r.code != nethttp.StatusOK {
			t.Fatalf("Alice: %s", r)
		}
		start = decode[gen.OrganizationManifest](t, r)
	})
	if start.State == "" {
		t.FailNow()
	}

	var created gen.Organization
	t.Run("T148b GitHub makes the App, the API keeps its key and writes the installation, once", func(t *testing.T) {
		back := browser(t, "POST", start.FormUrl, url.Values{"manifest": {start.Manifest}})
		code := back.Query().Get("code")
		if back.Path != "/created" || back.Query().Get("state") != start.State || code == "" {
			t.Fatalf("GitHub sent the browser to %s", back)
		}
		if r := c.call(t, "POST", "/organizations/org-c/app", bobTok, gen.OrganizationApp{Code: code, State: start.State}); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob with Alice's code: %s, want 403", r)
		}
		r := c.call(t, "POST", "/organizations/org-c/app", aliceTok, gen.OrganizationApp{Code: code, State: start.State})
		if r.code != nethttp.StatusCreated {
			t.Fatalf("Alice: %s", r)
		}
		created = decode[gen.Organization](t, r)
		if created.State != gen.OrganizationStateInstalling || created.InstallUrl == nil || !created.Managed {
			t.Errorf("after the App: %+v", created)
		}
		if r := c.call(t, "POST", "/organizations/org-c/app", aliceTok, gen.OrganizationApp{Code: code, State: start.State}); r.code != nethttp.StatusConflict {
			t.Errorf("the code again: %s, want 409", r)
		}
	})
	if created.InstallUrl == nil {
		t.FailNow()
	}

	t.Run("T148c installed: angband-authz accepts it, and an agent on org-c works", func(t *testing.T) {
		back := browser(t, "GET", *created.InstallUrl+"?state=x", nil)
		id := back.Query().Get("installation_id")
		if back.Path != "/installed" || id == "" {
			t.Fatalf("GitHub sent the browser to %s", back)
		}
		if r := c.call(t, "PUT", "/organizations/org-c/installation", aliceTok, gen.OrganizationInstallation{InstallationId: id}); r.code != nethttp.StatusOK {
			t.Fatalf("the installation: %s", r)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.installationAccepted(t, orgC) == "True/Valid" }) {
			t.Fatalf("org-c's installation: %q, want True/Valid", E.installationAccepted(t, orgC))
		}
		r := c.call(t, "GET", "/organizations", aliceTok, nil)
		l := decode[gen.OrganizationList](t, r)
		i := slices.IndexFunc(l.Organizations, func(o gen.Organization) bool { return o.Owner == orgC })
		if i < 0 || l.Organizations[i].State != gen.OrganizationStateReady {
			t.Errorf("the list: %s", r)
		}
		if r := c.call(t, "GET", "/organizations", bobTok, nil); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob lists: %s, want 403", r)
		}
		const name = "t148"
		t.Cleanup(func() { agentDown(t, aliceNS, name) })
		if r := alice.run(t, "", "up", repo, "--name", name, "--ttl", "10m"); r.code != 0 {
			t.Fatalf("up %s: %s", repo, r)
		}
		for target, want := range map[string]int{repo: 200, E.repo: 404} {
			if got := E.curlIn(t, aliceNS, agent.PodName(name), `-H "Authorization: token $GH_TOKEN" https://api.github.com/repos/`+target).code; got != want {
				t.Errorf("the agent reads %s: %d, want %d", target, got, want)
			}
		}
	})

	t.Run("T148d the store holds the API to its onboarded keys: it never reads one, signs, or reaches another environment", func(t *testing.T) {
		jwt, err := E.kc.CoreV1().ServiceAccounts(apiNS).CreateToken(bg(t), "angband-api",
			&authnv1.TokenRequest{Spec: authnv1.TokenRequestSpec{Audiences: []string{"openbao"}}}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		bao := func(cmd string) result {
			return E.exec(t, "openbao", "openbao-0", "sh", "-c", fmt.Sprintf(`export BAO_ADDR=https://127.0.0.1:8200 BAO_SKIP_VERIFY=true
				BAO_TOKEN=$(bao write -field=token auth/kubernetes/login role=angband-e2e-api jwt=%s) || exit 99; export BAO_TOKEN
				bao %s 2>&1`, jwt.Status.Token, cmd))
		}
		for what, cmd := range map[string]string{
			"signing with org-c's":  "write transit/sign/github-app-e2e_org-c/sha2-256 input=eA==",
			"reading org-c's":       "read transit/keys/github-app-e2e_org-c",
			"exporting it":          "read transit/export/signing-key/github-app-e2e_org-c",
			"making it exportable":  "write transit/keys/github-app-e2e_org-c/config exportable=true",
			"the first App's key":   "delete transit/keys/github-app-e2e",
			"letting it be deleted": "write transit/keys/github-app-e2e/config deletion_allowed=true",
			"another environment's": "delete transit/keys/github-app-prod_org-c",
			"a key for it":          "write transit/keys/github-app-prod_org-c/import ciphertext=AAAA type=rsa-2048",
		} {
			if r := bao(cmd); r.exit == 0 || !strings.Contains(r.stdout, "permission denied") {
				t.Errorf("%s: exit %d %s", what, r.exit, trunc(r.stdout, 300))
			}
		}
		if r := bao("write transit/keys/github-app-e2e_org-b/import ciphertext=AAAA type=rsa-2048"); r.exit == 0 || !strings.Contains(r.stdout, "existing key") {
			t.Errorf("importing over org-b's key: exit %d %s", r.exit, trunc(r.stdout, 300))
		}
	})

	t.Run("T148e the API changes only what it made; an admin removes it", func(t *testing.T) {
		if r := c.call(t, "DELETE", "/organizations/org-b", aliceTok, nil); r.code != nethttp.StatusConflict {
			t.Errorf("deleting org-b, made by hand: %s, want 409", r)
		}
		if r := c.call(t, "PUT", "/organizations/org-b/installation", aliceTok, gen.OrganizationInstallation{InstallationId: "1"}); r.code != nethttp.StatusConflict {
			t.Errorf("changing org-b's: %s, want 409", r)
		}
		if r := c.call(t, "DELETE", "/organizations/org-c", bobTok, nil); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob removes org-c: %s, want 403", r)
		}
		if r := c.call(t, "DELETE", "/organizations/org-c/key", aliceTok, nil); r.code != nethttp.StatusConflict {
			t.Errorf("org-c's key, while it's here: %s, want 409", r)
		}
		if r := c.call(t, "DELETE", "/organizations/org-c", aliceTok, nil); r.code != nethttp.StatusNoContent {
			t.Fatalf("Alice removes org-c: %s", r)
		}
		for _, x := range []struct {
			who, tok string
			want     int
		}{{"Bob", bobTok, nethttp.StatusForbidden}, {"Alice", aliceTok, nethttp.StatusNoContent}, {"Alice again", aliceTok, nethttp.StatusNotFound}} {
			if r := c.call(t, "DELETE", "/organizations/org-c/key", x.tok, nil); r.code != x.want {
				t.Errorf("%s deletes org-c's key: %s, want %d", x.who, r, x.want)
			}
		}
		if E.installationExists(t, orgC) {
			t.Error("org-c's GitHubInstallation is still there")
		}
		if r := alice.run(t, "", "up", repo, "--name", "t148-gone", "--ttl", "5m"); r.code == 0 || !strings.Contains(r.stderr, "Angband isn't installed on org-c") {
			t.Errorf("up on org-c after: %s", r)
		}
	})
}

// forgetOrganization deletes an onboarded organization's object, then its key (the store's root token): a leftover
// of an earlier run, and this run's.
func forgetOrganization(t *testing.T, owner string) {
	t.Helper()
	E.deleteInstallation(t, owner)
	_ = eventually(10*time.Second, 200*time.Millisecond, func() bool { return !E.installationExists(t, owner) })
	cmd := exec.Command("scripts/store.sh", "delete-app-key", "--env", "e2e", "--owner", owner)
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "not found") {
		t.Errorf("deleting %s's key: %v: %s", owner, err, out)
	}
}

// asOwnerOnGitHub is the owner's browser on the fake GitHub's pages (the PAT for their session): it doesn't follow
// redirects, the test reads where they go.
func asOwnerOnGitHub(t *testing.T, method, link string, form url.Values) *url.URL {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	hc, err := rest.HTTPClientFor(E.cfg)
	if err != nil {
		t.Fatal(err)
	}
	hc.CheckRedirect = func(*nethttp.Request, []*nethttp.Request) error { return nethttp.ErrUseLastResponse }
	tok, err := os.ReadFile(E.creds + "/" + owner)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := nethttp.NewRequestWithContext(bg(t), method, E.cfg.Host+"/api/v1/namespaces/angband-e2e-upstream/services/https:angband-fake-upstream:443/proxy"+u.Path+"?"+u.RawQuery,
		strings.NewReader(form.Encode()))
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("X-Fake-Host", "github.com")
	req.Header.Set("X-Fake-Authorization", "token "+strings.TrimSpace(string(tok)))
	return do(t, hc, req)
}

// installationExists says whether the GitHubInstallation is there.
func (e *env) installationExists(t *testing.T, name string) bool {
	t.Helper()
	_, err := e.dyn.Resource(installationGVR).Get(bg(t), name, metav1.GetOptions{})
	return err == nil
}

// do sends the browser's request and returns where the answer sends it.
func do(t *testing.T, hc *nethttp.Client, req *nethttp.Request) *url.URL {
	t.Helper()
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != nethttp.StatusFound {
		t.Fatalf("%s %s: %d %s", req.Method, req.URL.Path, resp.StatusCode, b)
	}
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u
}
