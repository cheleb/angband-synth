package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/fakeupstream"
)

// handlerTransport sends every request to a handler in the process (the fake GitHub), keeping its Host.
type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// fakeRuns are runs in memory.
type fakeRuns struct {
	mu      sync.Mutex
	runs    []Run
	started [][]string                   // the commands
	starts  []Start                      // what Start was given
	fail    error                        // Start's error, if set
	prefs   map[string]map[string]string // namespace → its user's preferences
	prefErr error                        // Preferences' error, if set
}

func (f *fakeRuns) Start(_ context.Context, s Start) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return "", f.fail
	}
	n := 0
	fmt.Sscan(s.Labels[LabelIssue], &n)
	name := fmt.Sprintf("%s-run%d", s.Repo, len(f.runs)+1)
	f.runs = append(f.runs, Run{Name: name, Namespace: s.Namespace, Owner: s.Owner, Repo: s.Repo, Issue: n,
		Trigger: s.Annotations[AnnotationTrigger], Started: time.Now().Add(-time.Second)})
	f.started = append(f.started, s.Command)
	f.starts = append(f.starts, s)
	return name, nil
}

func (f *fakeRuns) Preferences(_ context.Context, ns string) (map[string]string, error) {
	return f.prefs[ns], f.prefErr
}

func (f *fakeRuns) List(context.Context) ([]Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.runs), nil
}

func (f *fakeRuns) MarkReported(_ context.Context, r Run) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.runs {
		if f.runs[i].Name == r.Name && f.runs[i].Namespace == r.Namespace {
			f.runs[i].Reported = true
		}
	}
	return nil
}

func (f *fakeRuns) end(name string, ok bool, code int32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.runs {
		if f.runs[i].Name == name {
			f.runs[i].Ended, f.runs[i].Succeeded, f.runs[i].ExitCode = true, ok, &code
		}
	}
}

const owner, repo = "angband-e2e", "angband-spike"

// world is the fake GitHub with its people (the owner by the PAT, a triager), the controller as the App, and runs.
type world struct {
	t     *testing.T
	gh    *fakeupstream.Fake
	app   string // the App's token (the controller's, and the run's PRs)
	c     *Controller
	runs  *fakeRuns
	clock time.Time
}

func newWorld(t *testing.T, maxRuns int) *world {
	return newWorldWith(t, fmt.Sprintf(`
pollInterval: 60s
maxRuns: %d
repositories: [%s/%s]
triggers:
- {label: "angband:implement", profile: orca, command: [orca, run, implement_tested, "{{.Task}}"]}
`, maxRuns, owner, repo), nil)
}

// newWorldWith is a world with this controller configuration and these GitHub people (token → who), besides the
// owner and the triager.
func newWorldWith(t *testing.T, config string, people map[string]fakeupstream.User) *world {
	w := &world{t: t, clock: time.Now().UTC().Truncate(time.Second)}
	users := map[string]fakeupstream.User{"ghp_triager": {Login: "triager", Permission: "triage"}}
	maps.Copy(users, people)
	w.gh = fakeupstream.New(fakeupstream.Config{PAT: "ghp_owner", Owner: owner, Repos: []string{repo},
		Users: users, Now: func() time.Time { return w.clock }})
	w.app = w.gh.InstallationToken([]string{repo}, map[string]string{"issues": "write", "pull_requests": "write", "metadata": "read"})
	cfg, err := ParseConfig([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	w.runs = &fakeRuns{}
	w.c = &Controller{Cfg: cfg, Runs: w.runs, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		GitHub: &GitHub{BaseURL: "https://api.github.com", Token: w.app, HTTP: &http.Client{Transport: handlerTransport{w.gh}}}}
	return w
}

// as calls the fake GitHub as someone (a token), a minute later than the last call.
func (w *world) as(token, method, path string, body any) string {
	w.t.Helper()
	w.clock = w.clock.Add(time.Minute)
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, "https://api.github.com/repos/"+owner+"/"+repo+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "token "+token)
	rec := httptest.NewRecorder()
	w.gh.ServeHTTP(rec, req)
	if rec.Code/100 != 2 {
		w.t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (w *world) issue(title, body string) int {
	var out struct{ Number int }
	_ = json.Unmarshal([]byte(w.as("ghp_owner", "POST", "/issues", map[string]string{"title": title, "body": body})), &out)
	return out.Number
}

func (w *world) label(token string, n int, l string) {
	w.as(token, "POST", fmt.Sprintf("/issues/%d/labels", n), map[string]any{"labels": []string{l}})
}

func (w *world) poll() {
	w.t.Helper()
	w.clock = w.clock.Add(time.Minute)
	if err := w.c.Poll(context.Background()); err != nil {
		w.t.Fatalf("poll: %v", err)
	}
}

func (w *world) labels(n int) []string {
	var out struct{ Labels []struct{ Name string } }
	_ = json.Unmarshal([]byte(w.as("ghp_owner", "GET", fmt.Sprintf("/issues/%d", n), nil)), &out)
	var l []string
	for _, x := range out.Labels {
		l = append(l, x.Name)
	}
	slices.Sort(l)
	return l
}

func (w *world) comments(n int) []string {
	var out []struct{ Body string }
	_ = json.Unmarshal([]byte(w.as("ghp_owner", "GET", fmt.Sprintf("/issues/%d/comments", n), nil)), &out)
	var c []string
	for _, x := range out {
		c = append(c, x.Body)
	}
	return c
}

// A label by someone with write permission: claimed, a run with the issue's text as one argument, then its end on
// the issue (once), with the App's PR.
func TestLabelledByWriter(t *testing.T) {
	w := newWorld(t, 2)
	n := w.issue("Add a test", "for $(rm -rf /) and `this`")
	w.label("ghp_owner", n, "angband:implement")
	w.poll()
	if len(w.runs.started) != 1 {
		t.Fatalf("%d runs started, want 1", len(w.runs.started))
	}
	want := []string{"orca", "run", "implement_tested", "Add a test\n\nfor $(rm -rf /) and `this`"}
	if got := w.runs.started[0]; !slices.Equal(got, want) {
		t.Errorf("command %q, want %q", got, want)
	}
	if l := w.labels(n); !slices.Equal(l, []string{LabelRunning}) {
		t.Errorf("labels %v, want only %s", l, LabelRunning)
	}
	if c := w.comments(n); len(c) != 1 || !strings.Contains(c[0], "Started run `angband-spike-run1`") || !strings.Contains(c[0], "@angband-e2e") {
		t.Errorf("comments %q", c)
	}
	w.poll() // still running: nothing new
	if len(w.runs.started) != 1 || len(w.comments(n)) != 1 {
		t.Fatal("a second run, or a comment, while the first runs")
	}
	w.as(w.app, "POST", "/pulls", map[string]string{"title": "the run's", "head": "b", "base": "main"})
	w.runs.end("angband-spike-run1", true, 0)
	w.poll()
	c := w.comments(n)
	if len(c) != 2 || !strings.Contains(c[1], "succeeded") || !strings.Contains(c[1], "/pull/1") {
		t.Errorf("the end: %q", c)
	}
	if l := w.labels(n); !slices.Equal(l, []string{LabelDone}) {
		t.Errorf("labels %v, want %s", l, LabelDone)
	}
	w.poll()
	if len(w.comments(n)) != 2 {
		t.Error("the end reported twice")
	}
}

// A label by a triager (GitHub lets triage label): refused, the label removed, and said why.
func TestLabelledByTriager(t *testing.T) {
	w := newWorld(t, 2)
	n := w.issue("Add a test", "")
	w.label("ghp_triager", n, "angband:implement")
	w.poll()
	if len(w.runs.started) != 0 {
		t.Fatal("a run started on a triager's label")
	}
	if l := w.labels(n); len(l) != 0 {
		t.Errorf("labels %v, want none", l)
	}
	if c := w.comments(n); len(c) != 1 || !strings.Contains(c[0], "@triager") || !strings.Contains(c[0], "`read` permission") {
		t.Errorf("comments %q", c)
	}
	// The control: the owner's label on the same issue starts it.
	w.label("ghp_owner", n, "angband:implement")
	w.poll()
	if len(w.runs.started) != 1 {
		t.Error("the control: the owner's label started nothing")
	}
}

// The text that was approved is the text that runs: an edit after the label (body or title) refuses the run.
func TestEditedAfterLabel(t *testing.T) {
	for name, edit := range map[string]map[string]string{"body": {"body": "something else"}, "title": {"title": "Something else"}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 2)
			n := w.issue("Add a test", "the task")
			w.label("ghp_owner", n, "angband:implement")
			w.clock = w.clock.Add(-time.Minute) // the edit in the label's second (GitHub's times are to the second: CI's T110)
			w.as("ghp_owner", "PATCH", fmt.Sprintf("/issues/%d", n), edit)
			w.poll()
			if len(w.runs.started) != 0 {
				t.Fatal("a run started on an issue edited after its label")
			}
			if c := w.comments(n); len(c) != 1 || !strings.Contains(c[0], "edited after the label") {
				t.Errorf("comments %q", c)
			}
			// The control: labelled again, it runs.
			w.label("ghp_owner", n, "angband:implement")
			w.poll()
			if len(w.runs.started) != 1 {
				t.Error("the control: labelled again after the edit, nothing started")
			}
		})
	}
}

// MaxRuns: past it, an issue waits (told once), then runs when one ends.
func TestMaxRuns(t *testing.T) {
	w := newWorld(t, 1)
	a, b := w.issue("A", ""), w.issue("B", "")
	w.label("ghp_owner", a, "angband:implement")
	w.label("ghp_owner", b, "angband:implement")
	w.poll()
	w.poll()
	if len(w.runs.started) != 1 {
		t.Fatalf("%d runs, want 1 (maxRuns 1)", len(w.runs.started))
	}
	if c := w.comments(b); len(c) != 1 || !strings.Contains(c[0], "Waiting") {
		t.Errorf("the waiting issue: %q (want one comment)", c)
	}
	// A restarted controller (a new process, nothing in memory) doesn't tell it again (CI's T111 with T114).
	w.c.waiting = nil
	w.poll()
	if c := w.comments(b); len(c) != 1 {
		t.Errorf("after a restart: %d comments, want still 1", len(c))
	}
	w.runs.end("angband-spike-run1", false, 7)
	w.poll()
	if len(w.runs.started) != 2 || w.runs.runs[1].Issue != b {
		t.Fatalf("after the first ended: %d runs", len(w.runs.started))
	}
	if c := w.comments(a); !strings.Contains(c[len(c)-1], "failed (exit code 7)") || !slices.Equal(w.labels(a), []string{LabelFailed}) {
		t.Errorf("the failed run: %q, labels %v", c, w.labels(a))
	}
}

// The claim: when the label is gone by the time the controller takes it (another replica, a person), nothing starts.
func TestClaimLost(t *testing.T) {
	w := newWorld(t, 2)
	n := w.issue("Add a test", "")
	w.label("ghp_owner", n, "angband:implement")
	issues, err := w.c.GitHub.LabelledIssues(context.Background(), owner, repo, "angband:implement")
	if err != nil || len(issues) != 1 {
		t.Fatal(issues, err)
	}
	w.as("ghp_owner", "DELETE", fmt.Sprintf("/issues/%d/labels/angband:implement", n), nil) // taken in between
	started, err := w.c.consider(context.Background(), &w.c.Cfg.Triggers[0], issues[0])
	if started || err != nil || len(w.runs.started) != 0 {
		t.Errorf("started %v, err %v, runs %d: want nothing", started, err, len(w.runs.started))
	}
	if l := w.labels(n); len(l) != 0 {
		t.Errorf("labels %v: the loser must not label", l)
	}
}

// A run that can't start: the issue says so, labelled failed.
func TestStartFails(t *testing.T) {
	w := newWorld(t, 2)
	w.runs.fail = fmt.Errorf("grant not accepted")
	n := w.issue("Add a test", "")
	w.label("ghp_owner", n, "angband:implement")
	_ = w.c.Poll(context.Background())
	if l := w.labels(n); !slices.Equal(l, []string{LabelFailed}) {
		t.Errorf("labels %v, want %s", l, LabelFailed)
	}
	if c := w.comments(n); len(c) != 1 || !strings.Contains(c[0], "grant not accepted") {
		t.Errorf("comments %q", c)
	}
}

func TestConfig(t *testing.T) {
	good := `
pollInterval: 60s
maxRuns: 2
repositories: [o/r]
triggers: [{label: "angband:implement", profile: orca, command: [orca, run, "{{.Task}}"]}]
`
	if _, err := ParseConfig([]byte(good)); err != nil {
		t.Fatalf("the control: %v", err)
	}
	for name, c := range map[string][2]string{
		"poll too often":                 {"pollInterval: 60s", "pollInterval: 5s"},
		"no run at all":                  {"maxRuns: 2", "maxRuns: 0"},
		"a bad repository":               {"[o/r]", "[o]"},
		"its own label":                  {`label: "angband:implement"`, `label: "angband:running"`},
		"an unknown field":               {"maxRuns: 2", "maxRuns: 2\nwebhook: true"},
		"a broken template":              {`"{{.Task}}"`, `"{{.Task"`},
		"an unknown field in a template": {`"{{.Task}}"`, `"{{.Secret}}"`},
	} {
		if _, err := ParseConfig([]byte(strings.Replace(good, c[0], c[1], 1))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	cfg, _ := ParseConfig([]byte(good))
	agents := &agent.Config{Profiles: map[string]agent.Profile{"orca": {Secrets: []string{"GITHUB_APP_RW", "ANTHROPIC_FEDERATED"}}}}
	if err := cfg.Check(agents); err != nil {
		t.Errorf("the control: %v", err)
	}
	agents.Profiles["orca"] = agent.Profile{Secrets: []string{"GITHUB_APP_RW", "CLAUDE_OAUTH"}}
	if err := cfg.Check(agents); err == nil || !strings.Contains(err.Error(), "subscription") {
		t.Errorf("a subscription for unattended runs: %v", err)
	}
	delete(agents.Profiles, "orca")
	if err := cfg.Check(agents); err == nil {
		t.Error("an unknown profile: accepted")
	}
	// 7g: the runs' credentials, as resolved. A subscription as the cluster's default is refused unless the controller
	// asks for another choice; asking for it is refused too.
	agents.Profiles["orca"] = agent.Profile{Secrets: []string{"GITHUB_APP_RW"}}
	agents.Credentials = agent.Credentials{"anthropic": {Default: "personal", Choices: map[string]agent.Credential{
		"federated": {Secret: "ANTHROPIC_FEDERATED"}, "personal": {Secret: "CLAUDE_OAUTH"}}}}
	if err := cfg.Check(agents); err == nil || !strings.Contains(err.Error(), "anthropic=personal is CLAUDE_OAUTH") {
		t.Errorf("a personal default, nothing asked: %v", err)
	}
	cfg.Credentials = map[string]string{"anthropic": "federated"}
	if err := cfg.Check(agents); err != nil {
		t.Errorf("the control, federated asked for: %v", err)
	}
	cfg.Credentials = map[string]string{"anthropic": "personal"}
	if err := cfg.Check(agents); err == nil {
		t.Error("personal asked for: accepted")
	}
	cfg.Credentials = map[string]string{"gemini": "x"}
	if err := cfg.Check(agents); err == nil {
		t.Error("an unknown provider: accepted")
	}
}

// WaitForGateway: a gateway that listens only after a while is waited for; one that never does is given up on.
func TestWaitForGateway(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	if _, err := WaitForGateway(context.Background(), addr, time.Second); err == nil {
		t.Fatal("nothing listening: no error")
	}
	go func() {
		time.Sleep(700 * time.Millisecond)
		if l, err := net.Listen("tcp", addr); err == nil {
			t.Cleanup(func() { l.Close() })
		}
	}()
	waited, err := WaitForGateway(context.Background(), addr, 10*time.Second)
	if err != nil || waited < 500*time.Millisecond {
		t.Errorf("a late listener: waited %s, %v", waited, err)
	}
}
