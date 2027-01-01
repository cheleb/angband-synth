package api

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// fakeGitHub answers the device flow by device code, and /user by token: enough to drive every path of a login.
type fakeGitHub struct {
	*httptest.Server
	asked, askedAsApp atomic.Int32 // GET /users/<handle>
}

// The device codes the fake knows, and what each one does.
const (
	dcPending  = "dc-pending"  // never approved
	dcSlow     = "dc-slow"     // asked too often
	dcExpired  = "dc-expired"  // expired
	dcDenied   = "dc-denied"   // the user said no
	dcAlice    = "dc-alice"    // approved by alice (githubId 1001)
	dcStranger = "dc-stranger" // approved by an account that isn't a user
)

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/device/code", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") != "Iv1.test" {
			http.Error(w, "bad client", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"device_code": dcAlice, "user_code": "WDJB-MJHT",
			"verification_uri": "https://github.com/login/device", "expires_in": 900, "interval": 5})
	})
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if c := r.Form.Get("code"); c != "" { // a browser's login (weblogin_test.go)
			res := map[string]any{"error": "bad_verification_code"}
			switch {
			case r.Form.Get("client_secret") != webSecret:
				res["error"] = "incorrect_client_credentials"
			case r.Form.Get("redirect_uri") != webCallback || r.Form.Get("code_verifier") != webVerifier:
			case c == "c-alice", c == "c-stranger":
				res = map[string]any{"access_token": "gho_" + c[2:]}
			}
			_ = json.NewEncoder(w).Encode(res)
			return
		}
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" {
			http.Error(w, "bad grant", http.StatusBadRequest)
			return
		}
		res := map[string]any{}
		switch dc := r.Form.Get("device_code"); dc {
		case dcPending:
			res["error"] = "authorization_pending"
		case dcSlow:
			res["error"], res["interval"] = "slow_down", 10
		case dcExpired:
			res["error"] = "expired_token"
		case dcDenied:
			res["error"] = "access_denied"
		case dcAlice:
			res["access_token"] = "gho_alice"
		case dcStranger:
			res["access_token"] = "gho_stranger"
		default:
			res["error"] = "incorrect_device_code"
		}
		_ = json.NewEncoder(w).Encode(res) // GitHub answers 200 even for errors
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer gho_alice":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1001, "login": "alice"})
		case "Bearer gho_stranger":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 4242, "login": "mallory"})
		default:
			http.Error(w, "bad token", http.StatusUnauthorized)
		}
	})
	mux.HandleFunc("GET /user/memberships/orgs/{org}", memberships) // approval_test.go
	mux.HandleFunc("GET /users/{handle}", func(w http.ResponseWriter, r *http.Request) {
		id, secret, basic := r.BasicAuth()
		if basic && (id != "Iv1.test" || secret != webSecret) {
			http.Error(w, "bad credentials", http.StatusUnauthorized)
			return
		}
		f.asked.Add(1)
		if basic {
			f.askedAsApp.Add(1)
		}
		switch strings.ToLower(r.PathValue("handle")) {
		case "mallory":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 4242, "login": "Mallory", "type": "User"})
		case "alice":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1001, "login": "alice", "type": "User"})
		case "acme":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 77, "login": "acme", "type": "Organization"})
		case "moved":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 78, "login": "someone-else", "type": "User"})
		case "down":
			http.Error(w, "oops", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// testServer is the API with the test configuration, GitHub faked, and a Kubernetes that answers nothing (the paths
// tested here never reach it).
func testServer(t *testing.T, gh *fakeGitHub, kube *rest.Config) (*Server, *httptest.Server) {
	t.Helper()
	c, err := ParseConfig([]byte(testAPIConfig + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if gh != nil {
		c.GitHub.URL, c.GitHub.APIURL = gh.URL, gh.URL
	}
	if kube == nil {
		kube = &rest.Config{Host: "https://127.0.0.1:1"}
	}
	// Granted the organizations the tests' repositories are in; what is refused without: TestGitHubAccess.
	granted := []string{"cheleb", "org"}
	users := userdir.Static(userdir.User{ID: aliceID, GitHub: "alice", GitHubID: 1001, Organizations: granted},
		userdir.User{ID: bobID, GitHub: "bob", GitHubID: 1002, Organizations: granted})
	s := &Server{Config: StaticConfig(c), Users: users, Tokens: NewTokens(newKey(t)), GitHub: &GitHubLogin{}, Version: "1.0.0-test",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Kube: kube}
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	return s, hs
}

type call struct {
	method, path, body, token string
	header                    map[string]string
}

func do(t *testing.T, hs *httptest.Server, c call) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(c.method, hs.URL+c.path, strings.NewReader(c.body))
	if err != nil {
		t.Fatal(err)
	}
	if c.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range c.header {
		req.Header.Set(k, v)
	}
	resp, err := hs.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}

// problem checks a problem answer: its status, its code, and its content type.
func problem(t *testing.T, what string, status int, h http.Header, b []byte, wantStatus int, wantCode gen.ProblemCode) {
	t.Helper()
	var p gen.Problem
	if err := json.Unmarshal(b, &p); err != nil || status != wantStatus || p.Code != wantCode || p.Status != wantStatus ||
		h.Get("Content-Type") != "application/problem+json" {
		t.Errorf("%s: %d %s (%s), want %d %s", what, status, b, h.Get("Content-Type"), wantStatus, wantCode)
	}
}

func TestInfo(t *testing.T) {
	_, hs := testServer(t, nil, nil)
	st, _, b := do(t, hs, call{method: "GET", path: "/v1/info"})
	var info gen.Info
	if err := json.Unmarshal(b, &info); err != nil || st != 200 || info.Version != "1.0.0-test" ||
		info.MinClientVersions["angband-cli"] != "1.2.0" || len(info.Login) != 1 || info.Login[0] != gen.GithubDevice {
		t.Errorf("info: %d %s", st, b)
	}
}

// Every operation but info and login needs a valid token of a current user.
func TestAuthentication(t *testing.T) {
	s, hs := testServer(t, nil, nil)
	stranger, _ := s.Tokens.Issue("c0ffee00-0000-4000-8000-000000000003", 3600e9)
	other := NewTokens(newKey(t))
	forged, _ := other.Issue("a11ce000-0000-4000-8000-000000000001", 3600e9)
	for _, path := range []string{"/v1/me", "/v1/agents", "/v1/agents/orca", "/v1/runs", "/v1/profiles", "/v1/credentials",
		"/v1/agents/orca/decisions"} {
		for name, tok := range map[string]string{"no token": "", "not ours": forged, "a user no longer there": stranger, "garbage": "x"} {
			st, h, b := do(t, hs, call{method: "GET", path: path, token: tok})
			problem(t, path+", "+name, st, h, b, 401, gen.Unauthenticated)
			if !strings.HasPrefix(h.Get("WWW-Authenticate"), "Bearer") {
				t.Errorf("%s, %s: no WWW-Authenticate", path, name)
			}
		}
	}
}

func TestClientVersion(t *testing.T) {
	_, hs := testServer(t, nil, nil)
	for v, want := range map[string]int{"1.1.9": 426, "1.2.0": 200, "2.0.0": 200, "nonsense": 426} {
		st, h, b := do(t, hs, call{method: "GET", path: "/v1/info", header: map[string]string{"Angband-Client": "angband-cli/" + v}})
		if want == 426 {
			problem(t, "angband-cli "+v, st, h, b, 426, gen.ClientTooOld)
		} else if st != want {
			t.Errorf("angband-cli %s: %d", v, st)
		}
	}
	if st, _, _ := do(t, hs, call{method: "GET", path: "/v1/info", header: map[string]string{"Angband-Client": "someone-else/0.0.1"}}); st != 200 {
		t.Errorf("a client with no minimum: %d", st)
	}
}

// What's refused before anything reaches Kubernetes (there is none here): a bad name, body or parameter, an exec that
// isn't a WebSocket of the protocol.
func TestUnknownAndInvalid(t *testing.T) {
	s, hs := testServer(t, nil, nil)
	tok, _ := s.Tokens.Issue("a11ce000-0000-4000-8000-000000000001", 3600e9)
	st, h, b := do(t, hs, call{method: "GET", path: "/v1/nothing", token: tok})
	problem(t, "an unknown path", st, h, b, 404, gen.NotFound)
	ws := map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": base64.StdEncoding.EncodeToString([]byte("sixteen bytes!!!"))}
	for _, c := range []call{
		{method: "PUT", path: "/v1/agents/Orca", body: `{"repository":"cheleb/angband-orca"}`},
		{method: "PUT", path: "/v1/agents/orca", body: `{"repository":"cheleb"}`},
		{method: "PUT", path: "/v1/agents/orca", body: `{"repository":"cheleb/angband-orca","ttlSeconds":59}`},
		{method: "PUT", path: "/v1/agents/orca", body: `{"repository":`},
		{method: "POST", path: "/v1/agents/orca/extend", body: `{"ttlSeconds":10}`},
		{method: "GET", path: "/v1/agents/orca/exec?command=sh"},
		{method: "GET", path: "/v1/agents/orca/exec", header: ws},
		{method: "GET", path: "/v1/agents/orca/exec?harness=true&command=sh", header: ws},
		{method: "GET", path: "/v1/agents/orca/exec?command=sh&tty=true&cols=0&rows=40", header: ws},
		{method: "GET", path: "/v1/agents/orca/exec?command=sh", header: ws},
		{method: "GET", path: "/v1/agents/orca/decisions?since=yesterday"},
	} {
		c.token = tok
		st, h, b := do(t, hs, c)
		problem(t, c.method+" "+c.path, st, h, b, 400, gen.Invalid)
	}
}

// The device flow's answers, up to the point where the user is known (the rest needs Kubernetes: envtest).
func TestDeviceLogin(t *testing.T) {
	gh := newFakeGitHub(t)
	_, hs := testServer(t, gh, nil)
	st, _, b := do(t, hs, call{method: "POST", path: "/v1/login/device"})
	var dl gen.DeviceLogin
	if err := json.Unmarshal(b, &dl); err != nil || st != 200 || dl.LoginId != dcAlice || dl.UserCode != "WDJB-MJHT" || dl.Interval != 5 {
		t.Fatalf("start: %d %s", st, b)
	}
	finish := func(dc string) (int, http.Header, []byte) {
		return do(t, hs, call{method: "POST", path: "/v1/login/device/token", body: `{"loginId":"` + dc + `"}`})
	}
	for dc, want := range map[string]int{dcPending: 5, dcSlow: 10} {
		st, _, b := finish(dc)
		var p gen.LoginPending
		if err := json.Unmarshal(b, &p); err != nil || st != 202 || p.RetryAfter != want {
			t.Errorf("%s: %d %s, want 202 with retryAfter %d", dc, st, b, want)
		}
	}
	st, h, b := finish(dcExpired)
	problem(t, "expired", st, h, b, 400, gen.LoginExpired)
	st, h, b = finish(dcDenied)
	problem(t, "denied", st, h, b, 400, gen.LoginRefused)
	st, h, b = finish("dc-made-up")
	problem(t, "a made-up login", st, h, b, 400, gen.Invalid)
	st, h, b = finish(dcStranger)
	problem(t, "an account that isn't a user", st, h, b, 403, gen.NotAUser)
	st, h, b = do(t, hs, call{method: "POST", path: "/v1/login/device/token", body: `{}`})
	problem(t, "no loginId", st, h, b, 400, gen.Invalid)

	gh.Close() // GitHub down
	st, h, b = do(t, hs, call{method: "POST", path: "/v1/login/device"})
	problem(t, "GitHub down", st, h, b, 503, gen.Unavailable)
}
