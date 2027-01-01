//go:build e2e

package e2e

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	nethttp "net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/api"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

const webCallback = "https://web.angband-e2e.test/login/callback" // = deploy/values/e2e.yaml api.webLogin.callbackUrl

// pkce is a random verifier, and its challenge.
func pkce() (verifier, challenge string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// webLogin is a browser's login up to GitHub's answer: the test plays the web backend (state, PKCE), and who says yes
// or no on the fake GitHub's page. It returns what GitHub gave the browser, and the verifier.
func (c *apiConn) webLogin(t *testing.T, who, action string) (url.Values, string) {
	t.Helper()
	verifier, challenge := pkce()
	state, _ := pkce()
	r := c.call(t, nethttp.MethodPost, "/login/web", "", gen.WebLoginRequest{State: state, CodeChallenge: challenge})
	if r.code != nethttp.StatusOK {
		t.Fatalf("start a browser's login: %s", r)
	}
	loc := onGitHub(t, decode[gen.WebLogin](t, r).AuthorizationUrl, who, action)
	if loc.Query().Get("state") != state {
		t.Fatalf("GitHub's answer has another state: %s", loc)
	}
	return loc.Query(), verifier
}

// onGitHub is a person on the fake GitHub's page, signed in with their own token, saying yes ("") or "deny": where it
// then sends their browser.
func onGitHub(t *testing.T, address, who, action string) *url.URL {
	t.Helper()
	page, err := url.Parse(address)
	if err != nil || page.Host != "github.com" {
		t.Fatalf("where to: %v %v", page, err)
	}
	tok, err := os.ReadFile(filepath.Join(E.creds, "writer-token-"+who))
	if err != nil {
		t.Fatal(err)
	}
	// Through the API server's proxy, as approve; the answer is a redirect to the web UI, not to be followed.
	hc, err := rest.HTTPClientFor(E.cfg)
	if err != nil {
		t.Fatal(err)
	}
	hc.CheckRedirect = func(*nethttp.Request, []*nethttp.Request) error { return nethttp.ErrUseLastResponse }
	u := E.kc.CoreV1().RESTClient().Post().AbsPath("/api/v1/namespaces/angband-e2e-upstream/services/https:angband-fake-upstream:443/proxy" + page.Path).URL()
	u.RawQuery = page.RawQuery
	req, err := nethttp.NewRequestWithContext(bg(t), nethttp.MethodPost, u.String(), strings.NewReader(url.Values{"action": {action}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Fake-Host", "github.com")
	req.Header.Set("X-Fake-Authorization", "token "+strings.TrimSpace(string(tok)))
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != nethttp.StatusFound || err != nil || !strings.HasPrefix(loc.String(), webCallback+"?") {
		t.Fatalf("GitHub's answer: %s, to %q", resp.Status, resp.Header.Get("Location"))
	}
	return loc
}

// Phase 8, step 8b: logging in with a browser, and an admin adding a user (T128).
func TestWebLogin(t *testing.T) {
	c := apiConnect(t)
	id := api.SignupID(90004)
	ns := "angband-u-" + id
	users := E.dyn.Resource(userGVR)
	t.Cleanup(func() {
		_ = users.Delete(bg(t), id, metav1.DeleteOptions{})
		_ = E.kc.CoreV1().Namespaces().Delete(bg(t), ns, metav1.DeleteOptions{})
	})
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	finish := func(q url.Values, verifier string) apiResp {
		return c.call(t, nethttp.MethodPost, "/login/web/token", "", gen.WebTokenRequest{Code: q.Get("code"), CodeVerifier: verifier})
	}

	t.Run("T128a a browser's login gives the user's token, once, for its own verifier only", func(t *testing.T) {
		q, verifier := c.webLogin(t, "e2e-bob", "")
		r := finish(q, verifier)
		if r.code != nethttp.StatusOK {
			t.Fatalf("Bob's login: %s", r)
		}
		tok := decode[gen.Token](t, r)
		if tok.User.Id.String() != bobID {
			t.Errorf("logged in as %+v", tok.User)
		}
		if r := c.call(t, nethttp.MethodGet, "/agents", tok.Token, nil); r.code != nethttp.StatusOK {
			t.Errorf("with the token: %s", r)
		}
		if r := finish(q, verifier); r.code != nethttp.StatusBadRequest || decode[gen.Problem](t, r).Code != gen.LoginExpired {
			t.Errorf("the same code again: %s", r)
		}
		q, _ = c.webLogin(t, "e2e-bob", "")
		if r := finish(q, strings.Repeat("x", 43)); r.code != nethttp.StatusBadRequest {
			t.Errorf("a stolen code, without its verifier: %s", r)
		}
		if q, _ := c.webLogin(t, "e2e-bob", "deny"); q.Get("error") != "access_denied" || q.Get("code") != "" {
			t.Errorf("refused on GitHub: %v", q)
		}
	})

	t.Run("T128b an account that isn't a user is told which it is; an admin adds it, and it logs in", func(t *testing.T) {
		q, verifier := c.webLogin(t, "e2e-dan", "")
		r := finish(q, verifier)
		if r.code != nethttp.StatusForbidden {
			t.Fatalf("Dan's login: %s", r)
		}
		p := decode[gen.Problem](t, r)
		if p.Code != gen.NotAUser || p.Account == nil || p.Account.GithubId != 90004 || p.Account.Github != "e2e-dan" {
			t.Fatalf("which account: %s", r)
		}
		add := gen.UserAddition{Github: p.Account.Github, GithubId: &p.Account.GithubId}
		if r := c.call(t, nethttp.MethodPost, "/users", c.token(t, "e2e-bob", bobID), add); r.code != nethttp.StatusForbidden {
			t.Errorf("Bob adds Dan: %s", r)
		}
		if r := bob.run(t, "", "users", "add", "e2e-dan"); r.code == 0 {
			t.Errorf("Bob, angband users add: %s", r)
		}
		aliceTok, other := c.token(t, "e2e-alice", aliceID), int64(90002)
		if r := c.call(t, nethttp.MethodPost, "/users", aliceTok, gen.UserAddition{Github: "e2e-dan", GithubId: &other}); r.code != nethttp.StatusConflict {
			t.Errorf("a handle and a number that don't go together: %s", r)
		}
		if _, err := users.Get(bg(t), id, metav1.GetOptions{}); err == nil {
			t.Fatal("a User already")
		}
		if r := c.call(t, nethttp.MethodPost, "/users", aliceTok, add); r.code != nethttp.StatusOK || decode[gen.User](t, r).Id.String() != id {
			t.Fatalf("Alice adds Dan: %s", r)
		}
		if r := alice.run(t, "", "users", "add", "e2e-dan"); r.code != 0 || !strings.Contains(r.stdout, "e2e-dan (GitHub account 90004): active") {
			t.Errorf("again, with the CLI: %s", r)
		}
		var tok string
		if !eventually(60*time.Second, 2*time.Second, func() bool {
			q, verifier := c.webLogin(t, "e2e-dan", "")
			if r = finish(q, verifier); r.code != nethttp.StatusOK {
				return false
			}
			tok = decode[gen.Token](t, r).Token
			r = c.call(t, nethttp.MethodGet, "/agents", tok, nil)
			return r.code == nethttp.StatusOK
		}) {
			t.Fatalf("Dan, once added: %s", r)
		}
	})

	t.Run("T128c the app's client secret isn't logged, nor GitHub's codes", func(t *testing.T) {
		secret, err := os.ReadFile(filepath.Join(E.creds, "oauth-client-secret"))
		if err != nil || len(secret) == 0 {
			t.Fatalf("the control: %v", err)
		}
		q, verifier := c.webLogin(t, "e2e-bob", "")
		if r := finish(q, verifier); r.code != nethttp.StatusOK {
			t.Fatalf("Bob's login: %s", r)
		}
		pods, err := E.kc.CoreV1().Pods(apiNS).List(bg(t), metav1.ListOptions{LabelSelector: "app=angband-api"})
		if err != nil || len(pods.Items) == 0 {
			t.Fatalf("angband-api's pods: %v", err)
		}
		for _, p := range pods.Items {
			b, err := E.kc.CoreV1().Pods(apiNS).GetLogs(p.Name, &corev1.PodLogOptions{}).DoRaw(bg(t))
			if err != nil {
				t.Fatal(err)
			}
			if l := string(b); !strings.Contains(l, `"login"`) || strings.Contains(l, string(secret)) || strings.Contains(l, q.Get("code")) || strings.Contains(l, verifier) {
				t.Errorf("%s's log: a secret, a code or a verifier, or no login at all", p.Name)
			}
		}
	})
}
