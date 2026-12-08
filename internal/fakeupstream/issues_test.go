package fakeupstream

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// raw is do for a response that may be a list.
func raw(t *testing.T, f *Fake, method, url, auth string, body any) (int, string) {
	t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, url, bytes.NewReader(b))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	f.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// TestIssues is what angband-controller relies on, with GitHub's behaviour as step 1 of plans/phase-7d-triggers.md
// saw it: labeled events with their actor, a label removed twice (200 then 404), lastEditedAt moving with the body
// only, the permission field's old levels, and the App's pull requests as a Bot's.
func TestIssues(t *testing.T) {
	// The clock starts now (the App JWT is signed with the real time) and moves a minute at a time.
	now := time.Now().UTC().Truncate(time.Second)
	start := now
	at := func(m int) string { return start.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	f := testFake(t, "")
	f.cfg.Now = func() time.Time { return now }
	f.cfg.Users = map[string]User{"ghp_triager": {Login: "triager", Permission: "triage"}, "ghp_writer": {Login: "writer", Permission: "write"}}
	_, out := do(t, f, "POST", "https://api.github.com/app/installations/42/access_tokens", "Bearer "+appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute),
		map[string]any{"repositories": []string{"repo-a"}, "permissions": map[string]string{"issues": "write", "pull_requests": "read"}})
	app := "token " + out["token"].(string)
	const base = "https://api.github.com/repos/angband-e2e/repo-a"
	must := func(code int, body string) string { // a success (2xx)
		t.Helper()
		if code/100 != 2 {
			t.Fatalf("%d %s", code, body)
		}
		return body
	}

	must(raw(t, f, "POST", base+"/issues", "token ghp_fakepat", map[string]string{"title": "add a test", "body": "the task"}))
	now = now.Add(time.Minute)
	must(raw(t, f, "POST", base+"/issues/1/labels", "token ghp_triager", map[string]any{"labels": []string{"angband:implement"}}))
	if body := must(raw(t, f, "GET", base+"/issues?labels=angband:implement&state=open", app, nil)); !strings.Contains(body, `"number":1`) {
		t.Errorf("list by label: %s", body)
	}
	if body := must(raw(t, f, "GET", base+"/issues?labels=other", app, nil)); body != "[]\n" {
		t.Errorf("another label: %s", body)
	}
	ev := must(raw(t, f, "GET", base+"/issues/1/events", app, nil))
	if !strings.Contains(ev, `"event":"labeled"`) || !strings.Contains(ev, `"login":"triager"`) || !strings.Contains(ev, `"name":"angband:implement"`) ||
		!strings.Contains(ev, at(1)) {
		t.Errorf("events: %s", ev)
	}
	// lastEditedAt: null, then the body's edit, unmoved by a label change.
	q := map[string]any{"query": "query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){issue(number:$number){lastEditedAt}}}",
		"variables": map[string]any{"owner": "angband-e2e", "name": "repo-a", "number": 1}}
	if body := must(raw(t, f, "POST", "https://api.github.com/graphql", app, q)); !strings.Contains(body, `"lastEditedAt":null`) {
		t.Errorf("never edited: %s", body)
	}
	now = now.Add(time.Minute)
	must(raw(t, f, "PATCH", base+"/issues/1", "token ghp_fakepat", map[string]string{"body": "another task"}))
	edited := now.Format(time.RFC3339)
	now = now.Add(time.Minute)
	must(raw(t, f, "POST", base+"/issues/1/labels", app, map[string]any{"labels": []string{"angband:running"}}))
	if body := must(raw(t, f, "POST", "https://api.github.com/graphql", app, q)); !strings.Contains(body, `"lastEditedAt":"`+edited+`"`) {
		t.Errorf("edited at %s, labelled a minute later: %s", edited, body)
	}
	must(raw(t, f, "PATCH", base+"/issues/1", "token ghp_fakepat", map[string]string{"title": "add two tests"}))
	if ev := must(raw(t, f, "GET", base+"/issues/1/events", app, nil)); !strings.Contains(ev, `"event":"renamed"`) {
		t.Errorf("a title change is a renamed event: %s", ev)
	}
	// The claim: one removal wins.
	if code, _ := raw(t, f, "DELETE", base+"/issues/1/labels/angband:implement", app, nil); code != 200 {
		t.Errorf("the first removal: %d", code)
	}
	if code, _ := raw(t, f, "DELETE", base+"/issues/1/labels/angband:implement", app, nil); code != 404 {
		t.Errorf("the second removal: %d, want 404", code)
	}
	must(raw(t, f, "POST", base+"/issues/1/comments", app, map[string]string{"body": "started run x"}))
	if body := must(raw(t, f, "GET", base+"/issues/1/comments", app, nil)); !strings.Contains(body, `"login":"angband-e2e[bot]"`) {
		t.Errorf("comments: %s", body)
	}
	for user, want := range map[string]string{"angband-e2e": `"permission":"admin"`, "writer": `"permission":"write"`,
		"triager": `"permission":"read","role_name":"triage"`, "someone": `"permission":"none"`} {
		if body := must(raw(t, f, "GET", base+"/collaborators/"+user+"/permission", app, nil)); !strings.Contains(body, want) {
			t.Errorf("%s: %s, want %s", user, body, want)
		}
	}
	// Pull requests: the App's is a Bot's.
	if code, _ := raw(t, f, "POST", base+"/pulls", app, map[string]string{"title": "x", "head": "b", "base": "main"}); code != 403 {
		t.Errorf("the control: a token with pull_requests: read creates a PR (%d)", code)
	}
	_, out = do(t, f, "POST", "https://api.github.com/app/installations/42/access_tokens", "Bearer "+appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute),
		map[string]any{"repositories": []string{"repo-a"}, "permissions": map[string]string{"pull_requests": "write"}})
	must(raw(t, f, "POST", base+"/pulls", "token "+out["token"].(string), map[string]string{"title": "the run's", "head": "b", "base": "main"}))
	if body := must(raw(t, f, "GET", base+"/pulls?state=all", app, nil)); !strings.Contains(body, `"type":"Bot"`) || !strings.Contains(body, "the run's") {
		t.Errorf("pulls: %s", body)
	}
	// Scopes still hold: the App's token doesn't see repo-b, and a read-only one can't label.
	if code, _ := raw(t, f, "GET", "https://api.github.com/repos/angband-e2e/repo-b/issues", app, nil); code != 404 {
		t.Errorf("repo-b: %d", code)
	}
	_, out = do(t, f, "POST", "https://api.github.com/app/installations/42/access_tokens", "Bearer "+appJWT(t, appKey, "Iv1.fakeclient", 9*time.Minute),
		map[string]any{"repositories": []string{"repo-a"}, "permissions": map[string]string{"contents": "read"}})
	if code, _ := raw(t, f, "POST", base+"/issues/1/labels", "token "+out["token"].(string), map[string]any{"labels": []string{"x"}}); code != 403 {
		t.Errorf("labelling without issues: write: %d", code)
	}
}
