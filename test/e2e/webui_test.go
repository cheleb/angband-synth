//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/cheleb/angband-synth/internal/api"
)

const (
	webNS     = "angband-web"
	webOrigin = "https://web.angband-e2e.test" // = deploy/values/e2e.yaml web.host
)

// browser is a person's: its cookies, and everything the web UI ever sent it. Through the ingress gateway, like the API's
// clients. It follows no redirect by itself.
type browser struct {
	http *nethttp.Client
	jar  nethttp.CookieJar
	got  *strings.Builder // every answer, headers and body: what a script in the page, or the person, could read
}

func newBrowser(t *testing.T, c *apiConn) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{jar: jar, got: &strings.Builder{}, http: &nethttp.Client{Transport: c.tr, Timeout: 60 * time.Second, Jar: jar,
		CheckRedirect: func(*nethttp.Request, []*nethttp.Request) error { return nethttp.ErrUseLastResponse }}}
}

type webResp struct {
	code int
	hdr  nethttp.Header
	body string
}

func (r webResp) String() string { return fmt.Sprintf("%d %s", r.code, trunc(r.body, 300)) }

// call sends what a page of the web UI would: its Origin on what changes something, unless hdr says another.
func (b *browser) call(t *testing.T, method, path, body string, hdr ...string) webResp {
	t.Helper()
	req, err := nethttp.NewRequestWithContext(bg(t), method, webOrigin+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if method != nethttp.MethodGet {
		req.Header.Set("Origin", webOrigin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := b.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	fmt.Fprintln(b.got, resp.Header, string(raw))
	return webResp{resp.StatusCode, resp.Header, string(raw)}
}

// login is a whole login: the page's button, GitHub, and back. It returns the page the browser lands on, and GitHub's
// code. joining is the page's JSON for asking to join, "" for a plain login.
func (b *browser) login(t *testing.T, who, joining string) (page, code string) {
	t.Helper()
	back := b.toGitHub(t, who, joining)
	r := b.call(t, nethttp.MethodGet, back.RequestURI(), "")
	if r.code != nethttp.StatusFound {
		t.Fatalf("%s, back from GitHub: %s", who, r)
	}
	return r.hdr.Get("Location"), back.Query().Get("code")
}

func (b *browser) toGitHub(t *testing.T, who, joining string) *url.URL {
	t.Helper()
	body := "{}"
	if joining != "" {
		body = `{"joining":` + joining + `}`
	}
	r := b.call(t, nethttp.MethodPost, "/api/login", body)
	var started struct{ URL string }
	if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &started) != nil {
		t.Fatalf("%s starts a login: %s", who, r)
	}
	return onGitHub(t, started.URL, who, "")
}

type webAccount struct {
	Github, Standing, Reason string
	Admin                    bool
}

// account is who the pages say is signed in; nil for nobody.
func (b *browser) account(t *testing.T) *webAccount {
	t.Helper()
	r := b.call(t, nethttp.MethodGet, "/api/session", "")
	var who struct{ Account *webAccount }
	if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &who) != nil {
		t.Fatalf("who is signed in: %s", r)
	}
	return who.Account
}

func (b *browser) standing(t *testing.T) string {
	t.Helper()
	if a := b.account(t); a != nil {
		return a.Standing
	}
	return "nobody"
}

// webPod is the running and ready pod of one of the web UI's Deployments.
func webPod(t *testing.T, app string) string {
	t.Helper()
	var name string
	if !eventually(3*time.Minute, time.Second, func() bool {
		pods, err := E.kc.CoreV1().Pods(webNS).List(bg(t), metav1.ListOptions{LabelSelector: "app=" + app})
		if err != nil {
			return false
		}
		for _, p := range pods.Items {
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue && p.DeletionTimestamp == nil {
					name = p.Name
					return true
				}
			}
		}
		return false
	}) {
		t.Fatalf("no ready pod of %s", app)
	}
	return name
}

// sql runs a statement in the web UI's database, from inside its pod: what someone who broke into it could do.
func sql(t *testing.T, statement string) {
	t.Helper()
	if r := E.exec(t, webNS, webPod(t, "angband-web-db"), "psql", "-U", "angband_web", "-d", "angband_web", "-v", "ON_ERROR_STOP=1", "-qc", statement); r.exit != 0 {
		t.Fatalf("%s: %s%s", statement, r.stdout, r.stderr)
	}
}

// Phase 8, step 8d: the web UI, deployed (T129). The journeys of a person who joins, through their browser.
func TestWebUI(t *testing.T) {
	c := apiConnect(t)
	id := api.SignupID(90004)
	users := E.dyn.Resource(userGVR)
	clean := func() {
		sql(t, "DELETE FROM registrations")
		_ = users.Delete(bg(t), id, metav1.DeleteOptions{})
		_ = E.kc.CoreV1().Namespaces().Delete(bg(t), "angband-u-"+id, metav1.DeleteOptions{})
	}
	clean()
	t.Cleanup(clean)
	state := func(id string) string {
		u, err := users.Get(bg(t), id, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		s, _, _ := unstructured.NestedString(u.Object, "spec", "state")
		return s
	}
	alice, bob, dan := newBrowser(t, c), newBrowser(t, c), newBrowser(t, c)
	start := time.Now()
	var codes []string // GitHub's, of every login

	t.Run("T129a a stranger sees the pages, and nothing else", func(t *testing.T) {
		b := newBrowser(t, c)
		for _, page := range []string{"/", "/login", "/register", "/requests"} {
			r := b.call(t, nethttp.MethodGet, page, "")
			if r.code != nethttp.StatusOK || !strings.Contains(r.body, "<html") || !strings.Contains(r.hdr.Get("Content-Security-Policy"), "default-src 'self'") {
				t.Errorf("%s: %s %v", page, r, r.hdr)
			}
		}
		if a := b.account(t); a != nil {
			t.Errorf("signed in as %+v", a)
		}
		if r := b.call(t, nethttp.MethodGet, "/api/registrations", ""); r.code != nethttp.StatusUnauthorized {
			t.Errorf("who is waiting: %s", r)
		}
		if r := b.call(t, nethttp.MethodPost, "/api/login", "{}", "Origin", "https://elsewhere.test"); r.code != nethttp.StatusForbidden {
			t.Errorf("from another site's page: %s", r)
		}
	})

	t.Run("T129b Alice and Bob sign in: one is an admin", func(t *testing.T) {
		for who, x := range map[string]struct {
			b     *browser
			admin bool
		}{"e2e-alice": {alice, true}, "e2e-bob": {bob, false}} {
			page, code := x.b.login(t, who, "")
			codes = append(codes, code)
			if a := x.b.account(t); page != "/login" || a == nil || a.Github != who || a.Standing != "user" || a.Admin != x.admin {
				t.Fatalf("%s: to %s, signed in as %+v", who, page, a)
			}
		}
	})

	t.Run("T129c Dan asks to join: waiting, and no User", func(t *testing.T) {
		page, code := dan.login(t, "e2e-dan", `{"message":"t129: let me in"}`)
		codes = append(codes, code)
		if a := dan.account(t); page != "/register" || a == nil || a.Github != "e2e-dan" || a.Standing != "waiting" {
			t.Fatalf("to %s, signed in as %+v", page, a)
		}
		if s := state(id); s != "" {
			t.Errorf("a User already, %s", s)
		}
		if r := alice.call(t, nethttp.MethodGet, "/api/registrations", ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, "t129: let me in") || !strings.Contains(r.body, "90004") {
			t.Errorf("Alice's list: %s", r)
		}
	})

	t.Run("T129d no one but an admin lets them in", func(t *testing.T) {
		for who, b := range map[string]*browser{"Bob": bob, "Dan": dan} {
			if r := b.call(t, nethttp.MethodGet, "/api/registrations", ""); r.code != nethttp.StatusForbidden || strings.Contains(r.body, "t129") {
				t.Errorf("%s's list: %s", who, r)
			}
			for _, path := range []string{"/api/registrations/90004/approve", "/api/registrations/90004/refuse"} {
				if r := b.call(t, nethttp.MethodPost, path, "{}"); r.code != nethttp.StatusForbidden {
					t.Errorf("%s, %s: %s", who, path, r)
				}
			}
		}
		// Nor the web UI by itself: it has no right on the Users (the control: angband-api has one, for angband signup).
		if E.canI(t, "system:serviceaccount:"+webNS+":angband-web", "create", "", "users", "") {
			t.Error("the web UI's ServiceAccount may create a User")
		}
		if !E.canI(t, "system:serviceaccount:"+apiNS+":angband-api", "create", "", "users", "") {
			t.Error("the control: angband-api may not create a User")
		}
		if s := state(id); s != "" {
			t.Errorf("Dan is a User, %s", s)
		}
	})

	t.Run("T129e the database says what it wants: GitHub knows the account", func(t *testing.T) {
		sql(t, "INSERT INTO registrations (github_id, github, state, requested_at) VALUES (90077, 'e2e-dan', 'waiting', now())")
		if r := alice.call(t, nethttp.MethodPost, "/api/registrations/90077/approve", ""); r.code != nethttp.StatusConflict {
			t.Errorf("a number that isn't the handle's: %s", r)
		}
		if s := state(api.SignupID(90077)); s != "" {
			t.Errorf("a User for it, %s", s)
		}
		sql(t, "DELETE FROM registrations WHERE github_id = 90077")
	})

	t.Run("T129f a login that isn't the browser's own is refused", func(t *testing.T) {
		expired := func(what string, b *browser, uri string) {
			t.Helper()
			if r := b.call(t, nethttp.MethodGet, uri, ""); r.code != nethttp.StatusFound || r.hdr.Get("Location") != "/login?failed=expired" || b.account(t) != nil {
				t.Errorf("%s: %s, to %s", what, r, r.hdr.Get("Location"))
			}
		}
		// Bob's answer from GitHub, slipped into a browser that asked for nothing, then into one that started its own login.
		other, victim := newBrowser(t, c), newBrowser(t, c)
		back := other.toGitHub(t, "e2e-bob", "")
		expired("no login in progress", victim, back.RequestURI())
		victim.toGitHub(t, "e2e-dan", "")
		expired("another login's state", victim, back.RequestURI())
		// The control: the browser it was for.
		if r := other.call(t, nethttp.MethodGet, back.RequestURI(), ""); r.hdr.Get("Location") != "/login" || other.standing(t) != "user" {
			t.Errorf("the control: %s, to %s", r, r.hdr.Get("Location"))
		}
		expired("the same answer again", newBrowser(t, c), back.RequestURI())
	})

	t.Run("T129g who is waiting outlives the database's pod", func(t *testing.T) {
		old := webPod(t, "angband-web-db")
		if err := E.kc.CoreV1().Pods(webNS).Delete(bg(t), old, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if p := webPod(t, "angband-web-db"); p == old {
			t.Fatalf("still %s", p)
		}
		var r webResp
		if !eventually(90*time.Second, 2*time.Second, func() bool {
			r = alice.call(t, nethttp.MethodGet, "/api/registrations", "")
			return r.code == nethttp.StatusOK
		}) || !strings.Contains(r.body, "t129: let me in") {
			t.Errorf("Alice's list, after: %s", r)
		}
	})

	t.Run("T129h refused, Dan is told why, and stays out", func(t *testing.T) {
		if r := alice.call(t, nethttp.MethodPost, "/api/registrations/90004/refuse", `{"reason":"t129: not now"}`); r.code != nethttp.StatusOK {
			t.Fatalf("Alice refuses: %s", r)
		}
		if a := dan.account(t); a == nil || a.Standing != "refused" || a.Reason != "t129: not now" {
			t.Errorf("Dan's session: %+v", a)
		}
		if r := alice.call(t, nethttp.MethodPost, "/api/registrations/90004/approve", ""); r.code != nethttp.StatusConflict {
			t.Errorf("approved once refused: %s", r)
		}
		again := newBrowser(t, c)
		if page, _ := again.login(t, "e2e-dan", `{"message":"please"}`); page != "/register" || again.standing(t) != "refused" {
			t.Errorf("asking again: to %s, %s", page, again.standing(t))
		}
		if s := state(id); s != "" {
			t.Errorf("Dan is a User, %s", s)
		}
	})

	t.Run("T129i approved, Dan signs in, and out", func(t *testing.T) {
		sql(t, "DELETE FROM registrations WHERE github_id = 90004")
		dan = newBrowser(t, c)
		dan.login(t, "e2e-dan", `{}`)
		if s := dan.standing(t); s != "waiting" {
			t.Fatalf("asked again: %s", s)
		}
		if r := alice.call(t, nethttp.MethodPost, "/api/registrations/90004/approve", ""); r.code != nethttp.StatusOK {
			t.Fatalf("Alice approves: %s", r)
		}
		if s := state(id); s != "active" {
			t.Fatalf("the User's state: %q", s)
		}
		if s := dan.standing(t); s != "approved" {
			t.Errorf("Dan's session, before logging in again: %s", s)
		}
		// Once the API sees the User.
		var page string
		if !eventually(60*time.Second, 2*time.Second, func() bool {
			var code string
			page, code = dan.login(t, "e2e-dan", "")
			codes = append(codes, code)
			return page == "/login" && dan.standing(t) == "user"
		}) {
			t.Fatalf("Dan signs in: to %s, %s", page, dan.standing(t))
		}
		u, _ := url.Parse(webOrigin)
		cookies := dan.jar.Cookies(u)
		if r := dan.call(t, nethttp.MethodPost, "/api/logout", ""); r.code != nethttp.StatusOK || dan.account(t) != nil {
			t.Errorf("signing out: %s; then %s", r, dan.standing(t))
		}
		// The cookie kept aside is worth nothing: the session is gone, not only the browser's copy of it.
		thief := newBrowser(t, c)
		thief.jar.SetCookies(u, cookies)
		if len(cookies) == 0 || thief.account(t) != nil {
			t.Errorf("with the old cookie (%d): %s", len(cookies), thief.standing(t))
		}
	})

	t.Run("T129j suspended, Dan is told so", func(t *testing.T) {
		dan.login(t, "e2e-dan", "")
		if s := dan.standing(t); s != "user" {
			t.Fatalf("the control: %s", s)
		}
		setUserState(t, id, "suspended")
		// angband-api refuses their token at the next call, so the session ends; logging in says why.
		if !eventually(30*time.Second, time.Second, func() bool { return dan.account(t) == nil }) {
			t.Errorf("the open session: %s", dan.standing(t))
		}
		again := newBrowser(t, c)
		if page, _ := again.login(t, "e2e-dan", `{"message":"t129: me again"}`); page != "/login?failed=suspended" || again.account(t) != nil {
			t.Errorf("logging in: to %s, %s", page, again.standing(t))
		}
	})

	t.Run("T129k the web UI reaches its database and the API; only it reaches the database", func(t *testing.T) {
		es, err := E.kc.DiscoveryV1().EndpointSlices("default").List(bg(t), metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=kubernetes"})
		if err != nil || len(es.Items) == 0 || len(es.Items[0].Endpoints) == 0 {
			t.Fatalf("the API server's address: %v", err)
		}
		apiServer := target{"the Kubernetes API", es.Items[0].Endpoints[0].Addresses[0], strconv.Itoa(int(*es.Items[0].Ports[0].Port))}
		db, web := target{"the database", "angband-web-db." + webNS, "5432"}, target{"the web UI", "angband-web." + webNS, "8080"}
		angband := target{"angband-api", "angband-api." + apiNS, "8080"}
		store, public := target{"the store", "openbao.openbao", "8200"}, target{"the internet", "1.1.1.1", "443"}
		gateway := target{"the egress gateway", "angband-egress." + E.egress, "443"}

		server, postgres := E.netprobeIn(t, webNS, "app=angband-web"), E.netprobeIn(t, webNS, "app=angband-web-db")
		verdict(t, "from the web UI", E.reach(t, webNS, server, "netprobe", []target{db, angband}), true)
		verdict(t, "from the web UI", E.reach(t, webNS, server, "netprobe", []target{apiServer, store, gateway, public}), false)
		verdict(t, "from the database", E.reach(t, webNS, postgres, "netprobe", []target{angband, web, apiServer, store, public}), false)
		// A pod no policy holds back: what stops it is at the other end.
		elsewhere := intruderIn(t, "default")
		verdict(t, "from elsewhere, the control", E.reach(t, "default", elsewhere, "netprobe", []target{apiServer, public}), true)
		verdict(t, "from elsewhere", E.reach(t, "default", elsewhere, "netprobe", []target{db, web, angband}), false)
	})

	t.Run("T129l no browser got an Angband token, and no log has a secret", func(t *testing.T) {
		const token = "ang1."
		if tok := c.token(t, "e2e-bob", bobID); !strings.HasPrefix(tok, token) {
			t.Fatalf("the control: a token starts with %q", tok[:5])
		}
		for who, b := range map[string]*browser{"Alice": alice, "Bob": bob, "Dan": dan} {
			if got := b.got.String(); !strings.Contains(got, "__Host-angband-session=") || strings.Contains(got, token) {
				t.Errorf("%s's browser: an Angband token, or no session at all", who)
			}
		}
		password, err := os.ReadFile(filepath.Join(E.creds, "web-db-password"))
		if err != nil || len(password) == 0 || len(codes) == 0 {
			t.Fatalf("the control: %v, %d codes", err, len(codes))
		}
		log := E.logs(t, webNS, "app=angband-web", start)
		if !strings.Contains(log, "registration of e2e-dan (90004): approved by "+aliceID) {
			t.Errorf("the control: who approved whom isn't logged: %s", trunc(log, 2000))
		}
		for _, secret := range append(codes, token, string(password)) {
			if strings.Contains(log, secret) {
				t.Error("the web UI's log has a token, a code or the password")
			}
		}
	})
}
