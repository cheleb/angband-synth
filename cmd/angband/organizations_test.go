package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/apiclient"
)

// organizations serves org-c's onboarding: start, the App kept for code C1, its installation 77, and its removal.
func (f *fakeAPI) organizations(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	f.orgState = gen.OrganizationStateInstalling
	org := func() gen.Organization {
		f.mu.Lock()
		defer f.mu.Unlock()
		return gen.Organization{Owner: "org-c", Managed: true, State: f.orgState, App: new("Iv23.c"),
			InstallUrl: new("https://github.example/apps/angband-org-c/installations/new")}
	}
	mux.HandleFunc("GET /v1/organizations", auth(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(gen.OrganizationList{Organizations: []gen.Organization{
			{Owner: "angbandspikeorg", State: gen.OrganizationStateReady, Anthropic: &gen.AnthropicLink{Name: new("acme"), State: gen.AnthropicLinkStateReady},
				Google: &gen.GoogleLink{Name: new("gcp"), State: gen.GoogleLinkStateReady}}, org()}})
	}))
	mux.HandleFunc("GET /v1/me/onboardings", auth(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(gen.OrganizationList{Organizations: []gen.Organization{}})
	}))
	mux.HandleFunc("PUT /v1/organizations/{owner}/approval", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.OrganizationApproval
		_ = json.NewDecoder(r.Body).Decode(&b)
		if r.PathValue("owner") != "org-f" {
			problem(w, 409, gen.Conflict, "Angband knows "+r.PathValue("owner")+" already")
			return
		}
		_ = json.NewEncoder(w).Encode(gen.Organization{Owner: "org-f", Managed: true, State: gen.OrganizationStateApproved, Onboarder: &b.User,
			ExpiresAt: new(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))})
	}))
	mux.HandleFunc("GET /v1/anthropic-organizations", auth(func(w http.ResponseWriter, _ *http.Request) {
		l := []gen.AnthropicOrganization{{Name: "acme", State: gen.AnthropicOrganizationStateReady, LinkedBy: []string{"angbandspikeorg"}},
			{Name: "other", State: gen.AnthropicOrganizationStateRefused, Detail: new("Refused: no"), LinkedBy: []string{}}}
		f.mu.Lock()
		for _, a := range f.anthAdded {
			l = append(l, gen.AnthropicOrganization{Name: a.Name, State: gen.AnthropicOrganizationStateReady, Managed: true, LinkedBy: []string{}})
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(gen.AnthropicOrganizationList{AnthropicOrganizations: l})
	}))
	mux.HandleFunc("POST /v1/anthropic-organizations", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.AnthropicOrganizationNew
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.anthAdded = append(f.anthAdded, b)
		f.mu.Unlock()
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(gen.AnthropicOrganization{Name: b.Name, State: gen.AnthropicOrganizationStateChecking, Managed: true, LinkedBy: []string{}})
	}))
	mux.HandleFunc("DELETE /v1/anthropic-organizations/{name}", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") == "acme" {
			problem(w, 409, gen.Conflict, "acme is linked by angbandspikeorg: unlink it first")
			return
		}
		w.WriteHeader(204)
	}))
	mux.HandleFunc("PUT /v1/organizations/{owner}/anthropic", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.OrganizationAnthropic
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Name != nil && *b.Name != "acme" {
			problem(w, 409, gen.Conflict, "the Anthropic organization "+*b.Name+" isn't ready (refused)")
			return
		}
		o := org()
		o.Anthropic = &gen.AnthropicLink{State: gen.AnthropicLinkStateNone}
		if b.Name != nil {
			o.Anthropic = &gen.AnthropicLink{Name: b.Name, State: gen.AnthropicLinkStateReady}
		}
		_ = json.NewEncoder(w).Encode(o)
	}))
	mux.HandleFunc("GET /v1/google-cloud-projects", auth(func(w http.ResponseWriter, _ *http.Request) {
		l := []gen.GoogleCloudProject{{Name: "gcp", State: gen.GoogleCloudProjectStateReady, LinkedBy: []string{"angbandspikeorg"}},
			{Name: "gcp-no", State: gen.GoogleCloudProjectStateRefused, Detail: new("Refused: invalid_target"), LinkedBy: []string{}}}
		f.mu.Lock()
		for _, p := range f.googleAdded {
			l = append(l, gen.GoogleCloudProject{Name: p.Name, State: gen.GoogleCloudProjectStateReady, Managed: true, LinkedBy: []string{}})
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(gen.GoogleCloudProjectList{GoogleCloudProjects: l})
	}))
	mux.HandleFunc("POST /v1/google-cloud-projects", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.GoogleCloudProjectNew
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.googleAdded = append(f.googleAdded, b)
		f.mu.Unlock()
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(gen.GoogleCloudProject{Name: b.Name, State: gen.GoogleCloudProjectStateChecking, Managed: true, LinkedBy: []string{}})
	}))
	mux.HandleFunc("DELETE /v1/google-cloud-projects/{name}", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") == "gcp" {
			problem(w, 409, gen.Conflict, "gcp is linked by angbandspikeorg: unlink it first")
			return
		}
		w.WriteHeader(204)
	}))
	mux.HandleFunc("PUT /v1/organizations/{owner}/google", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.OrganizationGoogle
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.googleLinks = append(f.googleLinks, r.PathValue("owner")+" "+deref(b.Name, "none"))
		f.mu.Unlock()
		o := org()
		o.Google = &gen.GoogleLink{State: gen.GoogleLinkStateNone}
		if b.Name != nil {
			o.Google = &gen.GoogleLink{Name: b.Name, State: gen.GoogleLinkStateReady}
		}
		_ = json.NewEncoder(w).Encode(o)
	}))
	mux.HandleFunc("POST /v1/organizations", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		_ = json.NewDecoder(r.Body).Decode(&f.orgStart)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(gen.OrganizationManifest{FormUrl: "https://github.example/organizations/org-c/settings/apps/new?state=S",
			Manifest: `{"name":"angband-org-c","redirect_url":"<x>"}`, State: "S"})
	}))
	mux.HandleFunc("POST /v1/organizations/org-c/app", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.OrganizationApp
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Code != "C1" || b.State != "S" {
			problem(w, 400, gen.LoginExpired, "GitHub refused the code")
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(org())
	}))
	mux.HandleFunc("PUT /v1/organizations/org-c/installation", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.OrganizationInstallation
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		if b.InstallationId == "77" {
			f.orgState = gen.OrganizationStateReady
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(org())
	}))
	mux.HandleFunc("DELETE /v1/organizations/{owner}", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("owner") != "org-c" {
			problem(w, 409, gen.Conflict, "angbandspikeorg wasn't onboarded here")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// angband organizations add runs GitHub's manifest flow through a browser on this machine: its page posts the
// manifest to GitHub, GitHub's code comes back to it, then the installation; then it waits for the check.
func TestOrganizations(t *testing.T) {
	f := newFakeAPI(t)
	t.Setenv(apiclient.LoginEnv, filepath.Join(t.TempDir(), "login.json"))
	if code, out, errs := runCLI(t, "", "login", "--api", f.URL, "--ca", f.caFile(t)); code != 0 {
		t.Fatalf("login: %d %q %q", code, out, errs)
	}
	code, out, _ := runCLI(t, "", "organizations")
	if l := strings.Split(out, "\n"); code != 0 || !strings.HasPrefix(l[0], "ORGANIZATION") || !strings.HasPrefix(l[2], "org-c ") || !strings.Contains(l[2], "installing") {
		t.Errorf("the list: %d %q", code, out)
	}
	if !strings.Contains(out, "ANTHROPIC") || !strings.Contains(out, "acme (ready)") || !strings.Contains(out, "gcp (ready)") || strings.Contains(out, "Angband's own") {
		t.Errorf("the list's Anthropic organizations: %q", out)
	}
	if code, out, _ := runCLI(t, "", "organizations", "anthropic"); code != 0 || !strings.Contains(out, "acme") || !strings.Contains(out, "Refused: no") {
		t.Errorf("the Anthropic organizations: %d %q", code, out)
	}
	if code, out, errs := runCLI(t, "", "organizations", "anthropic", "org-c", "acme"); code != 0 || !strings.Contains(out, "org-c: its organization's Claude access comes from acme") {
		t.Errorf("linked: %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, "", "organizations", "anthropic", "org-c", "none"); code != 0 || !strings.Contains(out, "linked to no Anthropic organization") {
		t.Errorf("unlinked: %d %q %q", code, out, errs)
	}
	if code, _, errs := runCLI(t, "", "organizations", "anthropic", "org-c", "other"); code != 1 || !strings.Contains(errs, "isn't ready") {
		t.Errorf("to one not ready: %d %q", code, errs)
	}
	if code, _, _ := runCLI(t, "", "organizations", "anthropic", "org-c"); code != 2 {
		t.Errorf("no name: %d, want 2", code)
	}

	// Step 17e: an admin adds one with its IDs, waits for its check; removes one added here.
	if code, _, errs := runCLI(t, "", "organizations", "anthropic", "add", "beta"); code != 1 || !strings.Contains(errs, "--organization-id and --federation-rule") {
		t.Errorf("adding without IDs: %d %q", code, errs)
	}
	code, out, errs := runCLI(t, "", "organizations", "anthropic", "add", "beta", "--organization-id", "org-beta", "--federation-rule", "fdrl_beta0000", "--workspace", "wrkspc_beta0000")
	if code != 0 || !strings.Contains(out, "beta: ready") || !strings.Contains(out, "angband organizations anthropic <org> beta") {
		t.Errorf("added: %d %q %q", code, out, errs)
	}
	f.mu.Lock()
	if a := f.anthAdded; len(a) != 1 || a[0].OrganizationId != "org-beta" || a[0].FederationRuleId != "fdrl_beta0000" || deref(a[0].WorkspaceId, "") != "wrkspc_beta0000" || a[0].ServiceAccountId != nil {
		t.Errorf("what the API got: %+v", a)
	}
	f.mu.Unlock()
	if code, out, _ := runCLI(t, "", "organizations", "anthropic"); code != 0 || !strings.Contains(out, "LINKED BY") || !strings.Contains(out, "angbandspikeorg") {
		t.Errorf("listed with their links: %d %q", code, out)
	}
	if code, _, errs := runCLI(t, "", "organizations", "anthropic", "remove", "acme", "--yes"); code != 1 || !strings.Contains(errs, "unlink it first") {
		t.Errorf("removing a linked one: %d %q", code, errs)
	}
	if code, out, errs := runCLI(t, "", "organizations", "anthropic", "remove", "beta", "--yes"); code != 0 || !strings.Contains(out, "beta: removed") {
		t.Errorf("removed: %d %q %q", code, out, errs)
	}

	// Step 18e: the same for Google Cloud projects. Linking says who may use the project at once, and asks.
	if code, _, errs := runCLI(t, "", "organizations", "google", "add", "gcp-b", "--project-id", "beta-gemini"); code != 1 || !strings.Contains(errs, "--project-number") {
		t.Errorf("adding a project without its IDs: %d %q", code, errs)
	}
	code, out, errs = runCLI(t, "", "organizations", "google", "add", "gcp-b", "--project-id", "beta-gemini", "--project-number", "100000000002", "--pool", "angband", "--provider", "cluster")
	if code != 0 || !strings.Contains(out, "gcp-b: ready") || !strings.Contains(out, "angband organizations google <org> gcp-b") {
		t.Errorf("a project added: %d %q %q", code, out, errs)
	}
	f.mu.Lock()
	if want := (gen.GoogleCloudProjectNew{Name: "gcp-b", ProjectId: "beta-gemini", ProjectNumber: "100000000002", Pool: "angband", Provider: "cluster"}); len(f.googleAdded) != 1 || f.googleAdded[0] != want {
		t.Errorf("what the API got: %+v", f.googleAdded)
	}
	f.mu.Unlock()
	if code, out, _ := runCLI(t, "", "organizations", "google"); code != 0 || !strings.Contains(out, "LINKED BY") || !strings.Contains(out, "Refused: invalid_target") {
		t.Errorf("the projects: %d %q", code, out)
	}
	if code, _, errs := runCLI(t, "n\n", "organizations", "google", "org-c", "gcp"); code != 1 || !strings.Contains(errs, "at once: alice (agents,runs)") || strings.Contains(errs, "erin") {
		t.Errorf("linking, not confirmed: %d %q", code, errs)
	}
	if code, out, errs := runCLI(t, "y\n", "organizations", "google", "org-c", "gcp"); code != 0 || !strings.Contains(out, "org-c: its organization's Gemini access comes from gcp") {
		t.Errorf("linked: %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, "", "organizations", "google", "org-d", "gcp"); code != 0 || !strings.Contains(errs, "nobody is granted org-d's access yet") {
		t.Errorf("linked, nobody granted: %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, "", "organizations", "google", "org-c", "none"); code != 0 || !strings.Contains(out, "linked to no Google Cloud project") {
		t.Errorf("unlinked: %d %q %q", code, out, errs)
	}
	f.mu.Lock()
	if got := strings.Join(f.googleLinks, ","); got != "org-c gcp,org-d gcp,org-c none" {
		t.Errorf("the links the API got: %s", got)
	}
	f.mu.Unlock()
	if code, _, errs := runCLI(t, "", "organizations", "google", "remove", "gcp", "--yes"); code != 1 || !strings.Contains(errs, "unlink it first") {
		t.Errorf("removing a linked project: %d %q", code, errs)
	}
	if code, out, errs := runCLI(t, "", "organizations", "google", "remove", "gcp-b", "--yes"); code != 0 || !strings.Contains(out, "gcp-b: removed") {
		t.Errorf("a project removed: %d %q %q", code, out, errs)
	}
	if code, _, _ := runCLI(t, "", "organizations", "google", "org-c"); code != 2 {
		t.Errorf("no project: %d, want 2", code)
	}
	var stdout, stderr syncBuffer
	exit := make(chan int, 1)
	go func() {
		exit <- run([]string{"organizations", "add", "org-c"}, strings.NewReader(""), &stdout, &stderr)
	}()
	open := regexp.MustCompile(`Open (http://127\.0\.0\.1:\d+)/ `)
	var base string
	for deadline := time.Now().Add(10 * time.Second); base == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m := open.FindStringSubmatch(stdout.String()); m != nil {
			base = m[1]
		}
	}
	if base == "" {
		t.Fatalf("no page to open: %q %q", stdout.String(), stderr.String())
	}
	if f.orgStart.RedirectUrl != base+"/created" || f.orgStart.SetupUrl == nil || *f.orgStart.SetupUrl != base+"/installed" {
		t.Errorf("where GitHub sends the browser back: %+v", f.orgStart)
	}
	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string) (*http.Response, string) {
		t.Helper()
		resp, err := browser.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	if _, page := get("/"); !strings.Contains(page, `action="https://github.example/organizations/org-c/settings/apps/new?state=S"`) ||
		!strings.Contains(page, `value="{&#34;name&#34;:&#34;angband-org-c&#34;,&#34;redirect_url&#34;:&#34;&lt;x&gt;&#34;}"`) {
		t.Errorf("the form: %s", page)
	}
	if _, page := get("/created?code=C1&state=other"); !strings.Contains(page, "Not this onboarding's") {
		t.Errorf("another state: %s", page)
	}
	if resp, _ := get("/created?code=C1&state=S"); resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "https://github.example/apps/angband-org-c/installations/new" {
		t.Errorf("after the App's creation: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, page := get("/installed?installation_id=77&setup_action=install"); !strings.Contains(page, "Installed") {
		t.Errorf("after the install: %s", page)
	}
	select {
	case c := <-exit:
		if c != 0 || !strings.Contains(stdout.String(), "org-c: ready") {
			t.Errorf("add: %d %q %q", c, stdout.String(), stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("add didn't end")
	}
	if code, out, errs := runCLI(t, "", "organizations", "remove", "org-c", "--yes"); code != 0 || !strings.Contains(out, "org-c: removed") {
		t.Errorf("remove: %d %q %q", code, out, errs)
	}
	if code, out, errs := runCLI(t, "", "organizations", "accept", "org-f", "ALICE"); code != 0 || !strings.Contains(out, "org-f: alice may onboard it until 20") || !strings.Contains(out, "angband organizations add org-f") {
		t.Errorf("accept: %d %q %q", code, out, errs)
	}
	if code, _, errs := runCLI(t, "", "organizations", "accept", "org-c", "alice"); code != 1 || !strings.Contains(errs, "knows org-c already") {
		t.Errorf("accept, for one Angband knows: %d %q", code, errs)
	}
	if code, _, _ := runCLI(t, "", "organizations", "accept", "org-f"); code != 2 {
		t.Errorf("accept, no one named: %d, want 2", code)
	}
	if code, _, errs := runCLI(t, "", "organizations", "remove", "angbandspikeorg", "--yes"); code != 1 || !strings.Contains(errs, "wasn't onboarded here") {
		t.Errorf("remove the configuration's: %d %q", code, errs)
	}
	if code, _, _ := runCLI(t, "", "organizations", "add"); code != 2 {
		t.Errorf("add without an organization: %d", code)
	}
}
