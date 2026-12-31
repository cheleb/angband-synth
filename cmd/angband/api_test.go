package main

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/apiclient"
	"github.com/cheleb/angband-synth/internal/execproto"
)

// fakeAPI answers the calls the CLI makes, as angband-api would, for one user and one agent, orca.
type fakeAPI struct {
	*httptest.Server
	mu    sync.Mutex
	polls int
	seen  []string // method path, and the Angband-Client header
	// changed is the last change to a user: method, path, state
	changed string
	// org-c's onboarding (organizations_test.go)
	orgState    gen.OrganizationState
	anthAdded   []gen.AnthropicOrganizationNew // step 17e: Anthropic organizations added, ready once listed
	googleAdded []gen.GoogleCloudProjectNew
	googleLinks []string
	orgStart    gen.OrganizationStart
}

const fakeDan = "da400000-0000-4000-8000-000000000004"

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{}
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.seen = append(f.seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Angband-Client"))
			f.mu.Unlock()
			if r.Header.Get("Authorization") != "Bearer tok-alice" {
				problem(w, 401, gen.Unauthenticated, "log in: angband login")
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST /v1/login/device", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(gen.DeviceLogin{LoginId: "L1", UserCode: "WDJB-MJHT", VerificationUri: "https://github.com/login/device",
			Interval: 1, ExpiresAt: time.Now().Add(15 * time.Minute)})
	})
	mux.HandleFunc("POST /v1/login/device/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.polls++
		n := f.polls
		f.mu.Unlock()
		if n == 1 { // approved at the second poll
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(gen.LoginPending{RetryAfter: 1})
			return
		}
		_ = json.NewEncoder(w).Encode(gen.Token{Token: "tok-alice", ExpiresAt: time.Now().Add(12 * time.Hour), User: gen.Me{Github: "alice"}})
	})
	mux.HandleFunc("POST /v1/signup", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(gen.Token{Token: "tok-alice", ExpiresAt: time.Now().Add(12 * time.Hour), User: gen.Me{Github: "alice", State: gen.UserStatePending}})
	})
	mux.HandleFunc("GET /v1/runs", auth(func(w http.ResponseWriter, r *http.Request) {
		name := map[string]string{"": "orca-mine1", "organization": "orca-ours1"}[r.URL.Query().Get("owner")]
		_ = json.NewEncoder(w).Encode(gen.RunList{Runs: []gen.Run{{Name: name, Harness: new("claude"), Repository: "o/orca", State: gen.RunStateSucceeded}}})
	}))
	mux.HandleFunc("GET /v1/runs/{run}/output", auth(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.PathValue("run")+" "+r.URL.RawQuery+"\n")
	}))
	mux.HandleFunc("GET /v1/users", auth(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(gen.UserList{Users: []gen.User{
			{Id: uuid.MustParse(fakeDan), Github: "dan", GithubId: 4, State: gen.UserStatePending},
			{Id: uuid.MustParse("a11ce000-0000-4000-8000-000000000001"), Github: "alice", GithubId: 1, State: gen.UserStateActive,
				Federated: []gen.FederatedGrant{{Owner: "Org-C", Agents: true, Runs: true}}},
			{Id: uuid.MustParse("e41e0000-0000-4000-8000-000000000005"), Github: "erin", GithubId: 5, State: gen.UserStateSuspended,
				Federated: []gen.FederatedGrant{{Owner: "org-c", Agents: true}}}}})
	}))
	change := auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.UserUpdate
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.changed = r.Method + " " + r.URL.Path + " " + string(b.State)
		f.mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(gen.User{})
	})
	mux.HandleFunc("GET /v1/me/secrets", auth(func(w http.ResponseWriter, r *http.Request) {
		at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
		_ = json.NewEncoder(w).Encode(gen.PersonalSecretList{Secrets: []gen.PersonalSecret{{Name: "A_KEY"}, {Name: "CLAUDE_OAUTH", UpdatedAt: &at}}})
	}))
	secret := auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.PersonalSecretValue
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.changed = r.Method + " " + r.URL.Path + " " + b.Value
		f.mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(gen.PersonalSecret{Name: r.PathValue("secret")})
	})
	mux.HandleFunc("GET /v1/repositories", auth(func(w http.ResponseWriter, r *http.Request) {
		why := "the App left"
		_ = json.NewEncoder(w).Encode(gen.DeclaredRepositoryList{Repositories: []gen.DeclaredRepository{
			{Repository: "o/Mine", DeclaredBy: new("alice"), Profile: new("repo-rw"), State: gen.DeclaredRepositoryStateWatched,
				Triggers: []gen.RepositoryTrigger{{Label: "a", Command: []string{"one"}, RunAs: new(gen.Labeller)}}},
			{Repository: "o/values", State: gen.DeclaredRepositoryStateRefused, Detail: &why}}})
	}))
	repository := auth(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.changed = r.Method + " " + r.URL.Path + " " + strings.TrimSpace(string(b))
		f.mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_ = json.NewEncoder(w).Encode(gen.DeclaredRepository{Repository: "o/Mine"})
	})
	mux.HandleFunc("POST /v1/repositories", repository)
	mux.HandleFunc("PUT /v1/repositories/{owner}/{repo}", repository)
	mux.HandleFunc("DELETE /v1/repositories/{owner}/{repo}", repository)
	mux.HandleFunc("PUT /v1/me/secrets/{secret}", secret)
	mux.HandleFunc("DELETE /v1/me/secrets/{secret}", secret)
	mux.HandleFunc("POST /v1/users", auth(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.changed = "POST /v1/users " + strings.TrimSpace(string(b))
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(gen.User{Github: "Eve", GithubId: 5, State: gen.UserStateActive})
	}))
	mux.HandleFunc("PATCH /v1/users/{id}", change)
	mux.HandleFunc("DELETE /v1/users/{id}", change)
	mux.HandleFunc("PUT /v1/users/{id}/organizations/{owner}", change)
	mux.HandleFunc("DELETE /v1/users/{id}/organizations/{owner}", change)
	mux.HandleFunc("GET /v1/agents", auth(func(w http.ResponseWriter, r *http.Request) {
		a := gen.Agent{Name: "orca", Harness: new("antigravity"), Repository: "cheleb/angband-orca", State: gen.AgentStateReady, Grant: gen.Grant{State: gen.GrantStateAccepted}}
		a.Workspace.State = gen.AgentWorkspaceStateReady
		_ = json.NewEncoder(w).Encode(gen.AgentList{Agents: []gen.Agent{a}})
	}))
	mux.HandleFunc("PUT /v1/agents/{name}", auth(func(w http.ResponseWriter, r *http.Request) {
		var body gen.AgentStart
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("Accept") != "text/event-stream" {
			problem(w, 400, gen.Invalid, "the CLI asks for the steps")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		ev := func(name string, v any) {
			b, _ := json.Marshal(v)
			_, _ = w.Write([]byte("event: " + name + "\ndata: " + string(b) + "\n\n"))
		}
		ev("progress", gen.Progress{Message: "grant " + r.PathValue("name") + ": for " + body.Repository})
		if body.Profile != nil && *body.Profile == "nope" {
			ev("error", gen.Problem{Status: 400, Code: gen.Invalid, Title: "Bad Request", Detail: new(`no profile "nope" (the cluster has repo-rw)`)})
			return
		}
		ev("progress", gen.Progress{Message: "agent " + r.PathValue("name") + " up"})
		ev("done", gen.Agent{Name: r.PathValue("name")})
	}))
	mux.HandleFunc("GET /v1/agents/{name}/exec", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") != "orca" {
			problem(w, 404, gen.NotFound, "no agent "+r.PathValue("name"))
			return
		}
		up := websocket.Upgrader{Subprotocols: []string{execproto.Protocol}}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// An echo: the input back on stdout once it ends, the command on stderr, exit 7.
		var in []byte
		for {
			_, b, err := conn.ReadMessage()
			if err != nil || b[0] == execproto.CloseStdin {
				break
			}
			in = append(in, b[1:]...)
		}
		_ = conn.WriteMessage(websocket.BinaryMessage, append([]byte{execproto.Stdout}, in...))
		_ = conn.WriteMessage(websocket.BinaryMessage, append([]byte{execproto.Stderr}, r.URL.Query().Get("harness")+strings.Join(r.URL.Query()["command"], " ")...))
		b, _ := json.Marshal(execproto.ExitFrame{Code: new(7)})
		_ = conn.WriteMessage(websocket.BinaryMessage, append([]byte{execproto.Exit}, b...))
		_, _, _ = conn.ReadMessage()
	}))
	f.organizations(mux, auth)
	f.images(mux, auth)
	f.Server = httptest.NewTLSServer(mux)
	t.Cleanup(f.Close)
	return f
}

func problem(w http.ResponseWriter, status int, code gen.ProblemCode, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(gen.Problem{Status: status, Code: code, Title: http.StatusText(status), Detail: &detail})
}

// caFile writes the fake's certificate, the CA the CLI must trust for it.
func (f *fakeAPI) caFile(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "ca.crt")
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.Certificate().Raw})
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoginThenTheAPI(t *testing.T) {
	f := newFakeAPI(t)
	login := filepath.Join(t.TempDir(), "login.json")
	t.Setenv(apiclient.LoginEnv, login)

	// Not trusted without its CA: refused, nothing saved.
	if code, _, errs := runCLI(t, "", "login", "--api", f.URL); code != 1 || !strings.Contains(errs, "certificate") {
		t.Errorf("an untrusted API: exit %d %q", code, errs)
	}
	code, out, errs := runCLI(t, "", "login", "--api", f.URL+"/v1/", "--ca", f.caFile(t))
	if code != 0 || !strings.Contains(errs, "enter the code WDJB-MJHT") || !strings.Contains(out, "logged in to "+f.URL+" as alice") {
		t.Fatalf("login: exit %d %q %q", code, out, errs)
	}
	st, err := os.Stat(login)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the saved login: %v %v", err, st)
	}

	// Logged in: user commands go through the API, saying so.
	code, out, errs = runCLI(t, "", "status")
	if code != 0 || !strings.Contains(out, "orca") || !strings.Contains(out, "antigravity") || !strings.Contains(out, "Ready") || !strings.Contains(out, "Accepted") || !strings.Contains(out, "Bound") {
		t.Errorf("status: exit %d %q %q", code, out, errs)
	}
	code, out, errs = runCLI(t, "", "up", "cheleb/angband-orca")
	if code != 0 || !strings.Contains(errs, "angband-api "+f.URL+", as alice") || out != "grant angband-orca: for cheleb/angband-orca\nagent angband-orca up\n" {
		t.Errorf("up: exit %d %q %q", code, out, errs)
	}
	code, out, errs = runCLI(t, "", "up", "cheleb/angband-orca", "--name", "orca", "--profile", "nope")
	if code != 1 || !strings.Contains(errs, `angband: no profile "nope"`) {
		t.Errorf("up refused: exit %d %q %q", code, out, errs)
	}
	code, out, errs = runCLI(t, "hello\n", "exec", "orca", "--", "cat", "-n")
	if code != 7 || out != "hello\n" || errs != "cat -n" {
		t.Errorf("exec: exit %d %q %q", code, out, errs)
	}
	code, out, errs = runCLI(t, "", "open", "orca")
	if code != 7 || out != "" || errs != "true" {
		t.Errorf("open asks for the harness, and no command: exit %d %q %q", code, out, errs)
	}
	if code, _, errs := runCLI(t, "", "exec", "kraken", "--", "id"); code != 1 || !strings.Contains(errs, "no agent kraken") {
		t.Errorf("exec in no agent: exit %d %q", code, errs)
	}
	// One's own runs, or the organization's when asked for.
	if code, out, errs := runCLI(t, "", "runs"); code != 0 || !strings.Contains(out, "orca-mine1") {
		t.Errorf("runs: exit %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, "", "runs", "--organization"); code != 0 || !strings.Contains(out, "orca-ours1") || strings.Contains(out, "orca-mine1") {
		t.Errorf("the organization's runs: exit %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, "", "output", "orca-ours1", "-f", "--organization"); code != 0 || out != "orca-ours1 follow=true&owner=organization\n" {
		t.Errorf("their output: exit %d %q %q", code, out, errs)
	}
	f.mu.Lock()
	for _, s := range f.seen {
		if !strings.HasSuffix(s, " angband-cli/"+version) {
			t.Errorf("a call without the client's name: %q", s)
		}
	}
	f.mu.Unlock()

	// A kubectl flag goes the kubeconfig's way (break-glass), and cache always does.
	if _, _, errs := runCLI(t, "", "-n", "other", "status"); !strings.Contains(errs, "angband-test-no-kubeconfig") && !strings.Contains(errs, "context") {
		t.Errorf("-n: %q, want the kubeconfig's way", errs)
	}
	if code, _, errs := runCLI(t, "", "status", "--api", "https://elsewhere.example"); code != 1 || !strings.Contains(errs, "not logged in to https://elsewhere.example") {
		t.Errorf("another API: exit %d %q", code, errs)
	}

	// An expired login says what to do.
	l, _ := apiclient.LoadLogin()
	l.ExpiresAt = time.Now().Add(-time.Minute)
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runCLI(t, "", "status"); code != 1 || !strings.Contains(errs, "expired") || !strings.Contains(errs, "angband login") {
		t.Errorf("expired: exit %d %q", code, errs)
	}
	// A login again reuses the saved URL and CA.
	if code, out, errs := runCLI(t, "", "login"); code != 0 || !strings.Contains(out, "as alice") {
		t.Errorf("login again: exit %d %q %q", code, out, errs)
	}

	if code, out, _ := runCLI(t, "", "logout"); code != 0 || !strings.Contains(out, "logged out of "+f.URL) {
		t.Errorf("logout: %d %q", code, out)
	}
	if _, err := os.Stat(login); !os.IsNotExist(err) {
		t.Errorf("the login is still there: %v", err)
	}
	if code, _, errs := runCLI(t, "", "status"); code != 1 || !strings.Contains(errs, "not logged in") {
		t.Errorf("after logout, want a refusal pointing at angband login: %d %q", code, errs)
	}
}

// angband signup waits for an admin, and angband users is the admin's.
func TestSignupAndUsers(t *testing.T) {
	f := newFakeAPI(t)
	login := filepath.Join(t.TempDir(), "login.json")
	t.Setenv(apiclient.LoginEnv, login)
	code, out, errs := runCLI(t, "", "signup", "--api", f.URL, "--ca", f.caFile(t))
	if code != 0 || !strings.Contains(out, "you've asked to join "+f.URL+" as alice") || !strings.Contains(out, "approve") {
		t.Fatalf("signup: %d %q %q", code, out, errs)
	}
	if _, err := os.Stat(login); err != nil {
		t.Errorf("the login isn't saved: %v", err)
	}
	code, out, _ = runCLI(t, "", "users")
	if l := strings.Split(out, "\n"); code != 0 || !strings.HasPrefix(l[0], "GITHUB") || !strings.HasPrefix(l[1], "dan ") || !strings.Contains(l[1], "pending") {
		t.Errorf("users: %d %q", code, out)
	}
	for _, c := range []struct {
		args        []string
		stdin, want string
		call        string
		code        int
	}{
		{[]string{"users", "approve", "DAN"}, "", "dan (GitHub account 4): active", "PATCH /v1/users/" + fakeDan + " active", 0},
		{[]string{"users", "approve", fakeDan}, "", "active", "PATCH /v1/users/" + fakeDan + " active", 0},
		{[]string{"users", "reject", "dan"}, "", "rejected", "DELETE /v1/users/" + fakeDan + " ", 0},
		{[]string{"users", "suspend", "dan"}, "n\n", "", "", 1},
		{[]string{"users", "suspend", "dan"}, "y\n", "suspended", "PATCH /v1/users/" + fakeDan + " suspended", 0},
		{[]string{"users", "suspend", "--yes", "dan"}, "", "suspended", "PATCH /v1/users/" + fakeDan + " suspended", 0},
		{[]string{"users", "add", "eve"}, "", "Eve (GitHub account 5): active", `POST /v1/users {"github":"eve"}`, 0},
		{[]string{"users", "add"}, "", "", "", 2},
		{[]string{"users", "approve", "nobody"}, "", "", "", 1},
		{[]string{"users", "approve"}, "", "", "", 2},
		{[]string{"users", "promote", "dan"}, "", "", "", 2},
		{[]string{"users", "organizations", "dan", "Org-B", "grant"}, "", "granted Org-B", "PUT /v1/users/" + fakeDan + "/organizations/Org-B ", 0},
		{[]string{"users", "organizations", "dan", "Org-B", "revoke"}, "", "no longer granted Org-B", "DELETE /v1/users/" + fakeDan + "/organizations/Org-B ", 0},
		{[]string{"users", "organizations", "dan", "Org-B", "both"}, "", "", "", 2},
		{[]string{"--context", "x", "users"}, "", "", "", 1},
	} {
		f.mu.Lock()
		f.changed = ""
		f.mu.Unlock()
		code, out, errs := runCLI(t, c.stdin, c.args...)
		if code != c.code || !strings.Contains(out, c.want) || f.changed != c.call {
			t.Errorf("%v: exit %d %q %q, changed %q; want exit %d %q, %q", c.args, code, out, errs, f.changed, c.code, c.want, c.call)
		}
	}
}

// angband secrets: the names and dates, a value from a pipe (its last newline left out) and never from the command line.
func TestSecrets(t *testing.T) {
	f := newFakeAPI(t)
	login := filepath.Join(t.TempDir(), "login.json")
	t.Setenv(apiclient.LoginEnv, login)
	if code, out, errs := runCLI(t, "", "login", "--api", f.URL, "--ca", f.caFile(t)); code != 0 {
		t.Fatalf("login: %d %q %q", code, out, errs)
	}
	code, out, _ := runCLI(t, "", "secrets")
	if l := strings.Split(out, "\n"); code != 0 || len(l) < 3 || !strings.HasPrefix(l[1], "A_KEY ") || !strings.HasSuffix(l[1], " -") || !strings.Contains(l[2], "2026-") {
		t.Errorf("secrets: %d %q", code, out)
	}
	for _, c := range []struct {
		args        []string
		stdin, want string
		call        string
		code        int
	}{
		{[]string{"secrets", "set", "A_KEY"}, "the-value\n", "A_KEY: stored", "PUT /v1/me/secrets/A_KEY the-value", 0},
		{[]string{"secrets", "set", "A_KEY"}, "two\nlines\r\n", "stored", "PUT /v1/me/secrets/A_KEY two\nlines", 0},
		{[]string{"secrets", "set", "A_KEY"}, "\n", "", "", 1},
		{[]string{"secrets", "delete", "A_KEY"}, "", "A_KEY: deleted", "DELETE /v1/me/secrets/A_KEY ", 0},
		{[]string{"secrets", "set", "A_KEY", "the-value"}, "", "", "", 2},
		{[]string{"secrets", "show", "A_KEY"}, "", "", "", 2},
		{[]string{"--context", "x", "secrets"}, "", "", "", 1},
	} {
		f.mu.Lock()
		f.changed = ""
		f.mu.Unlock()
		code, out, errs := runCLI(t, c.stdin, c.args...)
		if code != c.code || !strings.Contains(out, c.want) || f.changed != c.call || strings.Contains(out+errs, "the-value") {
			t.Errorf("%v: exit %d %q %q, changed %q; want exit %d %q, %q", c.args, code, out, errs, f.changed, c.code, c.want, c.call)
		}
	}
}

// angband repositories: the list, with why one isn't watched; a trigger set or removed leaves the others alone, and its
// command is what follows --.
func TestRepositories(t *testing.T) {
	f := newFakeAPI(t)
	t.Setenv(apiclient.LoginEnv, filepath.Join(t.TempDir(), "login.json"))
	if code, out, errs := runCLI(t, "", "login", "--api", f.URL, "--ca", f.caFile(t)); code != 0 {
		t.Fatalf("login: %d %q %q", code, out, errs)
	}
	code, out, errs := runCLI(t, "", "repositories")
	if l := strings.Split(out, "\n"); code != 0 || len(l) < 3 || strings.Join(strings.Fields(l[1]), " ") != "o/Mine alice watched a repo-rw labeller" ||
		strings.Join(strings.Fields(l[2]), " ") != "o/values - refused - - -" || !strings.Contains(errs, "o/values: the App left") {
		t.Errorf("repositories: %d %q %q", code, out, errs)
	}
	const one = `{"command":["one"],"label":"a","runAs":"labeller"}`
	for _, c := range []struct {
		args  string
		stdin string
		call  string
		code  int
	}{
		{"repositories declare o/mine", "", `POST /v1/repositories {"repository":"o/mine","triggers":[]}`, 0},
		{"repositories trigger o/mine b --profile p --run-as federated -- sh -c {{.Task}}", "",
			`PUT /v1/repositories/o/mine {"profile":"repo-rw","triggers":[` + one + `,{"command":["sh","-c","{{.Task}}"],"label":"b","profile":"p","runAs":"federated"}]}`, 0},
		{"repositories trigger o/mine a -- two", "", `PUT /v1/repositories/o/mine {"profile":"repo-rw","triggers":[{"command":["two"],"label":"a"}]}`, 0},
		{"repositories untrigger o/mine a", "", `PUT /v1/repositories/o/mine {"profile":"repo-rw","triggers":[]}`, 0},
		{"repositories untrigger o/mine z", "", "", 1},
		{"repositories trigger o/other a -- two", "", "", 1},
		{"repositories remove o/mine", "n\n", "", 1},
		{"repositories remove o/mine --yes", "", "DELETE /v1/repositories/o/mine ", 0},
		{"repositories declare mine", "", "", 1},
		{"repositories trigger o/mine a", "", "", 2},
		{"repositories declare o/mine -- x", "", "", 2},
		{"repositories forget o/mine", "", "", 2},
		{"--context x repositories", "", "", 1},
	} {
		f.mu.Lock()
		f.changed = ""
		f.mu.Unlock()
		if code, out, errs := runCLI(t, c.stdin, strings.Fields(c.args)...); code != c.code || f.changed != c.call {
			t.Errorf("%s: exit %d %q %q, changed %q; want exit %d, %q", c.args, code, out, errs, f.changed, c.code, c.call)
		}
	}
}
