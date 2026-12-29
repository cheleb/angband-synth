package fakeupstream

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	appKey, _     = rsa.GenerateKey(rand.Reader, 2048)
	clusterKey, _ = rsa.GenerateKey(rand.Reader, 2048)
	otherKey, _   = rsa.GenerateKey(rand.Reader, 2048)
)

func signJWT(t *testing.T, key *rsa.PrivateKey, kid string, c map[string]any) string {
	t.Helper()
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	b, _ := json.Marshal(c)
	in := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func testFake(t *testing.T, gitRoot string) *Fake {
	t.Helper()
	return New(Config{
		PAT: "ghp_fakepat", AppClientID: "Iv1.fakeclient", AppPublicKey: &appKey.PublicKey, InstallationID: "42",
		Owner: "angband-e2e", Repos: []string{"repo-a", "repo-b"}, GitRoot: gitRoot,
		APIKey: "sk-ant-api03-fakekey", Subscriptions: map[string]string{"sk-ant-oat01-fakeoauth": "alice", "sk-ant-oat01-bob": "bob"}, FederationRuleID: "fdrl_fake0001", OrganizationID: "org-fake",
		Federations: map[string]string{"fdrl_fake0002": "org-fake-2"},
		Issuer:      "https://kubernetes.default.svc.cluster.local", Subject: "system:serviceaccount:angband-egress:angband-authz",
		GoogleProviders: map[string]string{googleProvider: "acme-gemini"},
		JWKS:            StaticKeys{"k1": &clusterKey.PublicKey},
	})
}

func do(t *testing.T, h http.Handler, method, url, auth string, body any, hdr ...string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, url, rd)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func appJWT(t *testing.T, key *rsa.PrivateKey, iss string, life time.Duration) string {
	now := time.Now()
	return signJWT(t, key, "", map[string]any{"iss": iss, "iat": now.Add(-60 * time.Second).Unix(), "exp": now.Add(life).Unix()})
}

func TestInstallationToken(t *testing.T) {
	f := testFake(t, "")
	url := "https://api.github.com/app/installations/42/access_tokens"
	for name, c := range map[string]struct {
		jwt  string
		url  string
		body any
		want int
	}{
		"valid, all repos":         {appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute), url, nil, 201},
		"valid, narrowed":          {appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute), url, map[string]any{"repositories": []string{"repo-a"}}, 201},
		"repo outside":             {appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute), url, map[string]any{"repositories": []string{"repo-z"}}, 422},
		"wrong key":                {appJWT(t, otherKey, "Iv1.fakeclient", 9*time.Minute), url, nil, 401},
		"wrong issuer":             {appJWT(t, appKey, "Iv1.other", 9*time.Minute), url, nil, 401},
		"expired":                  {appJWT(t, appKey, "Iv1.fakeclient", -time.Minute), url, nil, 401},
		"too long":                 {appJWT(t, appKey, "Iv1.fakeclient", 30*time.Minute), url, nil, 401},
		"permission the App lacks": {appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute), url, map[string]any{"permissions": map[string]string{"administration": "write"}}, 422},
		"contents write":           {appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute), url, map[string]any{"permissions": map[string]string{"contents": "write"}}, 201},
		"unknown installation":     {appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute), "https://api.github.com/app/installations/7/access_tokens", nil, 404},
	} {
		code, out := do(t, f, "POST", c.url, "Bearer "+c.jwt, c.body)
		if code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, out, c.want)
			continue
		}
		if code == 201 && (!strings.HasPrefix(out["token"].(string), "ghs_") || out["expires_at"] == "") {
			t.Errorf("%s: malformed %v", name, out)
		}
	}
}

func TestGitHubScopes(t *testing.T) {
	f := testFake(t, "")
	_, out := do(t, f, "POST", "https://api.github.com/app/installations/42/access_tokens", "Bearer "+appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute),
		map[string]any{"repositories": []string{"repo-a"}, "permissions": map[string]string{"contents": "read"}})
	ghs := out["token"].(string)
	for _, c := range []struct { // in order: the issue is read back after it's created
		name, method, url, auth string
		body                    any
		want                    int
	}{
		{"zen, anonymous", "GET", "https://api.github.com/zen", "", nil, 200},
		{"user, no token", "GET", "https://api.github.com/user", "", nil, 401},
		{"user, PAT", "GET", "https://api.github.com/user", "token ghp_fakepat", nil, 200},
		{"user, wrong token", "GET", "https://api.github.com/user", "token ghp_nope", nil, 401},
		{"user, app token", "GET", "https://api.github.com/user", "token " + ghs, nil, 403},
		{"repo in scope", "GET", "https://api.github.com/repos/angband-e2e/repo-a", "token " + ghs, nil, 200},
		{"repo out of scope", "GET", "https://api.github.com/repos/angband-e2e/repo-b", "token " + ghs, nil, 404},
		{"repo, anonymous", "GET", "https://api.github.com/repos/angband-e2e/repo-a", "", nil, 404},
		{"repo, PAT", "GET", "https://api.github.com/repos/angband-e2e/repo-b", "Bearer ghp_fakepat", nil, 200},
		{"issue, read-only token", "POST", "https://api.github.com/repos/angband-e2e/repo-a/issues", "token " + ghs, map[string]string{"title": "x"}, 403},
		{"issue, PAT", "POST", "https://api.github.com/repos/angband-e2e/repo-a/issues", "token ghp_fakepat", map[string]string{"title": "x", "body": "b"}, 201},
		{"issue read back", "GET", "https://api.github.com/repos/angband-e2e/repo-a/issues/1", "token ghp_fakepat", nil, 200},
	} {
		if code, out := do(t, f, c.method, c.url, c.auth, c.body); code != c.want {
			t.Errorf("%s: %d %v, want %d", c.name, code, out, c.want)
		}
	}
}

func TestFederation(t *testing.T) {
	f := testFake(t, "")
	now := time.Now()
	good := map[string]any{"iss": "https://kubernetes.default.svc.cluster.local", "sub": "system:serviceaccount:angband-egress:angband-authz",
		"aud": []string{"https://api.anthropic.com"}, "iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	req := func(assertion string) map[string]string {
		return map[string]string{"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": assertion,
			"federation_rule_id": "fdrl_fake0001", "organization_id": "org-fake"}
	}
	url := "https://api.anthropic.com/v1/oauth/token"
	for name, c := range map[string]struct {
		body any
		want int
	}{
		"valid":          {req(signJWT(t, clusterKey, "k1", good)), 200},
		"other key":      {req(signJWT(t, otherKey, "k1", good)), 401},
		"unknown kid":    {req(signJWT(t, clusterKey, "k9", good)), 401},
		"wrong subject":  {req(signJWT(t, clusterKey, "k1", with("sub", "system:serviceaccount:x:y"))), 401},
		"wrong audience": {req(signJWT(t, clusterKey, "k1", with("aud", "https://example.com"))), 401},
		"wrong issuer":   {req(signJWT(t, clusterKey, "k1", with("iss", "https://evil"))), 401},
		"expired":        {req(signJWT(t, clusterKey, "k1", with("exp", now.Add(-time.Minute).Unix()))), 401},
		"wrong rule": {map[string]string{"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": signJWT(t, clusterKey, "k1", good),
			"federation_rule_id": "fdrl_other001", "organization_id": "org-fake"}, 400},
		"wrong organization": {map[string]string{"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": signJWT(t, clusterKey, "k1", good),
			"federation_rule_id": "fdrl_fake0001", "organization_id": "org-other"}, 401},
		"a second organization": {map[string]string{"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": signJWT(t, clusterKey, "k1", good),
			"federation_rule_id": "fdrl_fake0002", "organization_id": "org-fake-2"}, 200},
		"its rule, the first's organization": {map[string]string{"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": signJWT(t, clusterKey, "k1", good),
			"federation_rule_id": "fdrl_fake0002", "organization_id": "org-fake"}, 401},
	} {
		code, out := do(t, f, "POST", url, "", c.body)
		if code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, out, c.want)
			continue
		}
		if code == 200 {
			tok := out["access_token"].(string)
			if out["token_type"] != "Bearer" || out["expires_in"].(float64) <= 0 {
				t.Fatalf("malformed %v", out)
			}
			if code, _ := do(t, f, "GET", "https://api.anthropic.com/v1/models", "Bearer "+tok, nil); code != 200 {
				t.Errorf("the federated token doesn't work: %d", code)
			}
			// It says which organization it was exchanged for (16b).
			if _, out := do(t, f, "POST", "https://api.anthropic.com/v1/messages/count_tokens", "Bearer "+tok, map[string]any{}); out["organization"] != c.body.(map[string]string)["organization_id"] {
				t.Errorf("%s: count_tokens names %v, want %s", name, out["organization"], c.body.(map[string]string)["organization_id"])
			}
		}
	}
	if code, _ := do(t, f, "GET", "https://api.anthropic.com/v1/models", "", nil, "x-api-key", "sk-ant-api03-fakekey"); code != 200 {
		t.Errorf("static key: %d", code)
	}
	if code, _ := do(t, f, "GET", "https://api.anthropic.com/v1/models", "", nil, "x-api-key", "sk-ant-api03-wrong"); code != 401 {
		t.Errorf("wrong static key: %d", code)
	}
}

func TestJWKS(t *testing.T) {
	n := base64.RawURLEncoding.EncodeToString(clusterKey.PublicKey.N.Bytes())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sa-token" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"keys":[{"kty":"RSA","kid":"k1","n":"`+n+`","e":"AQAB","alg":"RS256","use":"sig"}]}`)
	}))
	defer srv.Close()
	j := &JWKS{URL: srv.URL, Headers: func() map[string]string { return map[string]string{"Authorization": "Bearer sa-token"} }}
	k, err := j.Key(t.Context(), "k1")
	if err != nil || k.N.Cmp(clusterKey.PublicKey.N) != 0 || k.E != 65537 {
		t.Fatalf("key %v err %v", k, err)
	}
	if _, err := j.Key(t.Context(), "k2"); err == nil {
		t.Fatal("unknown kid accepted")
	}
}

func TestEcho(t *testing.T) {
	f := testFake(t, "")
	code, out := do(t, f, "GET", "https://httpbin.org/anything?x=1", "token abc", nil, "X-Foo", "bar")
	h, _ := out["headers"].(map[string]any)
	if code != 200 || h["X-Foo"] != "bar" || h["Authorization"] != "token abc" {
		t.Fatalf("%d %v", code, out)
	}
	if code, _ := do(t, f, "GET", "https://httpbin.org/status/418", "", nil); code != 418 {
		t.Fatalf("status: %d", code)
	}
	if code, _ := do(t, f, "GET", "https://example.com/", "", nil); code != http.StatusMisdirectedRequest {
		t.Fatalf("unknown host: %d", code)
	}
}

// A real git client: clone and push with the PAT; a read-only installation token clones but can't push; no token,
// no clone.
func TestGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "angband-e2e", "repo-a")
	run := func(dir string, args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(root, "init", "-q", "--bare", "-b", "main", bare); err != nil {
		t.Fatal(out)
	}
	seed := t.TempDir()
	if out, err := run(seed, "init", "-q", "-b", "main"); err != nil {
		t.Fatal(out)
	}
	_ = os.WriteFile(filepath.Join(seed, "README"), []byte("hi\n"), 0o644)
	for _, a := range [][]string{{"add", "README"}, {"commit", "-q", "-m", "seed"}, {"push", "-q", bare, "main"}} {
		if out, err := run(seed, a...); err != nil {
			t.Fatal(out)
		}
	}
	f := testFake(t, root)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "github.com"
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	_, out := do(t, f, "POST", "https://api.github.com/app/installations/42/access_tokens", "Bearer "+appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute),
		map[string]any{"permissions": map[string]string{"contents": "read"}})
	ro := out["token"].(string)
	url := func(user string) string {
		u := strings.Replace(srv.URL, "http://", "http://"+user+"@", 1)
		return u + "/angband-e2e/repo-a"
	}
	work := t.TempDir()
	if out, err := run(work, "clone", "-q", url("x-access-token:ghp_fakepat"), "rw"); err != nil {
		t.Fatalf("clone with the PAT: %s", out)
	}
	_ = os.WriteFile(filepath.Join(work, "rw", "f"), []byte("x\n"), 0o644)
	for _, a := range [][]string{{"add", "f"}, {"commit", "-q", "-m", "x"}, {"push", "-q", "origin", "HEAD:refs/heads/b1"}} {
		if out, err := run(filepath.Join(work, "rw"), a...); err != nil {
			t.Fatalf("push with the PAT: %s", out)
		}
	}
	if out, err := run(work, "clone", "-q", url("x-access-token:"+ro), "ro"); err != nil {
		t.Fatalf("clone with a read-only token: %s", out)
	}
	_ = os.WriteFile(filepath.Join(work, "ro", "g"), []byte("y\n"), 0o644)
	_, _ = run(filepath.Join(work, "ro"), "add", "g")
	_, _ = run(filepath.Join(work, "ro"), "commit", "-q", "-m", "y")
	if out, err := run(filepath.Join(work, "ro"), "push", "-q", "origin", "HEAD:refs/heads/b2"); err == nil || !strings.Contains(out, "403") {
		t.Fatalf("push with a read-only token should be refused (403): err=%v %s", err, out)
	}
	if out, err := run(work, "clone", "-q", strings.Replace(url(""), "@", "", 1), "anon"); err == nil {
		t.Fatalf("anonymous clone should fail: %s", out)
	}
	// A pull request needs its head pushed: b1 was, b2 wasn't (refused), and b1 again once deleted.
	pr := func(head string) int {
		code, _ := do(t, f, "POST", "https://api.github.com/repos/angband-e2e/repo-a/pulls", "token ghp_fakepat",
			map[string]string{"title": "t", "head": head, "base": "main"})
		return code
	}
	if c := pr("b1"); c != 201 {
		t.Errorf("pull request from a pushed branch: %d, want 201", c)
	}
	if c := pr("b2"); c != 422 {
		t.Errorf("pull request from a branch never pushed: %d, want 422", c)
	}
	if c := pr("--upload-pack=x"); c != 422 {
		t.Errorf("pull request from an option-like head: %d, want 422", c)
	}
	if out, err := run(filepath.Join(work, "rw"), "push", "-q", "origin", "--delete", "b1"); err != nil {
		t.Fatalf("delete b1: %s", out)
	}
	if c := pr("b1"); c != 422 {
		t.Errorf("pull request from a deleted branch: %d, want 422", c)
	}
}

func TestMessages(t *testing.T) {
	f := testFake(t, "")
	key := []string{"x-api-key", "sk-ant-api03-fakekey"}
	if code, out := do(t, f, "POST", "https://api.anthropic.com/v1/messages/count_tokens", "", map[string]any{"model": "m", "messages": []any{}}, key...); code != 200 || out["input_tokens"].(float64) <= 0 {
		t.Fatalf("count_tokens: %d %v", code, out)
	}
	if code, _ := do(t, f, "POST", "https://api.anthropic.com/v1/messages/count_tokens", "", map[string]any{}); code != 401 {
		t.Fatalf("count_tokens without a key: %d", code)
	}
	// A subscription's token, as Bearer; another one is refused.
	for tok, who := range map[string]string{"sk-ant-oat01-fakeoauth": "alice", "sk-ant-oat01-bob": "bob"} {
		if code, out := do(t, f, "POST", "https://api.anthropic.com/v1/messages/count_tokens", "", map[string]any{"model": "m", "messages": []any{}}, "Authorization", "Bearer "+tok); code != 200 || out["subscriber"] != who {
			t.Fatalf("count_tokens with %s's subscription token: %d %v", who, code, out)
		}
	}
	if _, out := do(t, f, "POST", "https://api.anthropic.com/v1/messages/count_tokens", "", map[string]any{"model": "m", "messages": []any{}}, key...); out["subscriber"] != nil {
		t.Fatalf("an API key answered as a subscriber: %v", out)
	}
	if code, _ := do(t, f, "POST", "https://api.anthropic.com/v1/messages/count_tokens", "", map[string]any{"model": "m", "messages": []any{}}, "Authorization", "Bearer sk-ant-oat01-other"); code != 401 {
		t.Fatalf("count_tokens with another token: %d", code)
	}
	old := StreamDelay
	StreamDelay = time.Millisecond
	defer func() { StreamDelay = old }()
	b, _ := json.Marshal(map[string]any{"model": "m", "max_tokens": 200, "stream": true})
	req := httptest.NewRequest("POST", "https://api.anthropic.com/v1/messages", bytes.NewReader(b))
	req.Header.Set("x-api-key", "sk-ant-api03-fakekey")
	rec := httptest.NewRecorder()
	start := time.Now()
	f.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(body, "event: message_start") || !strings.HasSuffix(strings.TrimSpace(body), `{"type":"message_stop"}`) {
		t.Fatalf("stream: %d %q", rec.Code, body)
	}
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Fatalf("200 tokens at 1 ms each took %s", d)
	}
	if n := strings.Count(body, "event: content_block_delta"); n != 20 {
		t.Fatalf("%d deltas, want 20", n)
	}
}

// Two installations, each its own App and key on its own account, with a repository of the same name (step 14a): an
// App's JWT buys tokens only on its own installation, says whose installation it is, and a token reads only its own
// account's repository.
func TestTwoInstallations(t *testing.T) {
	bKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	f := New(Config{PAT: "ghp_fakepat", AppClientID: "Iv1.fakeclient", AppPublicKey: &appKey.PublicKey, InstallationID: "42",
		Owner: "angband-e2e", Repos: []string{"repo-a", "repo-b"},
		Installations: []Installation{{ID: "43", ClientID: "Iv1.orgb", PublicKey: &bKey.PublicKey, Owner: "org-b", Repos: []string{"repo-a"}}}})
	a, b := appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute), appJWT(t, bKey, "Iv1.orgb", 9*time.Minute)
	for name, c := range map[string]struct {
		jwt, id string
		want    int
		login   string
	}{
		"the first App, its installation": {a, "42", 200, "angband-e2e"},
		"the other App, its installation": {b, "43", 200, "org-b"},
		"the first App, the other's":      {a, "43", 404, ""},
		"the other App, the first's":      {b, "42", 404, ""},
		"the other App, the first's key":  {appJWT(t, appKey, "Iv1.orgb", 9*time.Minute), "43", 401, ""},
	} {
		code, out := do(t, f, "GET", "https://api.github.com/app/installations/"+c.id, "Bearer "+c.jwt, nil)
		acct, _ := out["account"].(map[string]any)
		login, _ := acct["login"].(string)
		if code != c.want || login != c.login {
			t.Errorf("%s: %d %v, want %d %s", name, code, out, c.want, c.login)
		}
	}
	token := func(jwt, id string) string {
		code, out := do(t, f, "POST", "https://api.github.com/app/installations/"+id+"/access_tokens", "Bearer "+jwt,
			map[string]any{"repositories": []string{"repo-a"}})
		if code != 201 {
			t.Fatalf("token on %s: %d %v", id, code, out)
		}
		return out["token"].(string)
	}
	ta, tb := token(a, "42"), token(b, "43")
	for name, c := range map[string]struct {
		tok, url string
		want     int
	}{
		"the first's token, its repo-a":   {ta, "angband-e2e/repo-a", 200},
		"the first's token, org-b's":      {ta, "org-b/repo-a", 404},
		"org-b's token, its repo-a":       {tb, "org-b/repo-a", 200},
		"org-b's token, the first's":      {tb, "angband-e2e/repo-a", 404},
		"a repository org-b doesn't have": {"ghp_fakepat", "org-b/repo-b", 404},
	} {
		if code, out := do(t, f, "GET", "https://api.github.com/repos/"+c.url, "token "+c.tok, nil); code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, out, c.want)
		}
	}
	if code, out := do(t, f, "GET", "https://api.github.com/installation/repositories", "token "+tb, nil); code != 200 ||
		!strings.Contains(fmt.Sprint(out["repositories"]), "org-b/repo-a") {
		t.Errorf("org-b's installation's repositories: %d %v", code, out)
	}
	// Suspended (step 14c's tests): org-b's tokens refused, old and new; the first installation's unchanged.
	if code, _ := do(t, f, "POST", "https://api.github.com/_fake/suspended/org-b", "token ghp_fakepat", nil); code != 200 {
		t.Fatalf("suspend: %d", code)
	}
	if code, _ := do(t, f, "GET", "https://api.github.com/repos/org-b/repo-a", "token "+tb, nil); code != 403 {
		t.Errorf("suspended, an old token: %d, want 403", code)
	}
	if code, _ := do(t, f, "POST", "https://api.github.com/app/installations/43/access_tokens", "Bearer "+b, nil); code != 403 {
		t.Errorf("suspended, a new token: %d, want 403", code)
	}
	if code, _ := do(t, f, "GET", "https://api.github.com/repos/angband-e2e/repo-a", "token "+ta, nil); code != 200 {
		t.Errorf("the other installation, while org-b is suspended: %d", code)
	}
	if code, _ := do(t, f, "POST", "https://api.github.com/_fake/suspended/org-b", "token "+ta, nil); code == 200 {
		t.Error("an installation token suspended one: only the PAT may")
	}
	if code, _ := do(t, f, "DELETE", "https://api.github.com/_fake/suspended/org-b", "token ghp_fakepat", nil); code != 200 {
		t.Fatalf("resume: %d", code)
	}
	if code, _ := do(t, f, "GET", "https://api.github.com/repos/org-b/repo-a", "token "+tb, nil); code != 200 {
		t.Errorf("resumed: %d", code)
	}
}

// Roles and admins per organization: owner/repo, or a short name for the first installation's account only.
func TestRolesPerOrganization(t *testing.T) {
	f := New(Config{PAT: "ghp_fakepat", Owner: "angband-e2e", Repos: []string{"x"},
		Installations: []Installation{{ID: "43", Owner: "org-b", Repos: []string{"x"}}},
		Users: map[string]User{"tb": {Login: "bob", Permission: "write", Roles: map[string]string{"org-b/x": "none"}},
			"ta": {Login: "alice", Permission: "write", AdminOf: []string{"org-b/x"}},
			"tc": {Login: "carol", Permission: "write", Roles: map[string]string{"x": "read"}}}})
	for who, want := range map[string]map[string]string{
		"bob":   {"angband-e2e/x": "write", "org-b/x": "none"},
		"alice": {"angband-e2e/x": "write", "org-b/x": "admin"},
		"carol": {"angband-e2e/x": "read", "org-b/x": "write"},
	} {
		for repo, perm := range want {
			_, out := do(t, f, "GET", "https://api.github.com/repos/"+repo+"/collaborators/"+who+"/permission", "token ghp_fakepat", nil)
			if out["permission"] != perm {
				t.Errorf("%s on %s: %v, want %s", who, repo, out["permission"], perm)
			}
		}
	}
}
