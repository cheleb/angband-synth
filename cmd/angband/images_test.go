package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/apiclient"
)

// images serves the list, with one ready, one a profile names that isn't listed, and one added, which its first reading
// finds inspecting.
func (f *fakeAPI) images(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	claude := gen.AgentImage{Name: "claude-1", Image: "docker.io/library/claude:dev", State: gen.AgentImageStateReady, Harnesses: &[]string{"claude"}, Profiles: []string{"repo-rw"}}
	var added *gen.AgentImage
	reads := 0
	mux.HandleFunc("GET /v1/agent-images", auth(func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		l := gen.AgentImageList{Images: []gen.AgentImage{claude}, Unlisted: []gen.UnlistedImage{{Image: "ghcr.io/acme/orca:1", Profiles: []string{"orca"}}}}
		if added != nil {
			if reads++; reads > 1 {
				added.State, added.Harnesses = gen.AgentImageStateReady, &[]string{"antigravity", "claude"}
				if strings.Contains(added.Image, "bad") {
					added.State, added.Harnesses, added.Detail = gen.AgentImageStateRefused, nil, new("its image has no harness")
				}
			}
			l.Images = append(l.Images, *added)
		}
		_ = json.NewEncoder(w).Encode(l)
	}))
	mux.HandleFunc("POST /v1/agent-images", auth(func(w http.ResponseWriter, r *http.Request) {
		var b gen.AgentImageNew
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		defer f.mu.Unlock()
		reads, added = 0, &gen.AgentImage{Name: "added-1", Image: "docker.io/library/" + b.Image, State: gen.AgentImageStateInspecting, Managed: true, Profiles: []string{}}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(added)
	}))
	mux.HandleFunc("POST /v1/agent-images/{name}/inspect", auth(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(claude)
	}))
	mux.HandleFunc("DELETE /v1/agent-images/{name}", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") == "claude-1" {
			problem(w, 409, gen.Conflict, "claude:dev is the image of repo-rw: give them another first")
			return
		}
		w.WriteHeader(204)
	}))
}

func TestImages(t *testing.T) {
	f := newFakeAPI(t)
	t.Setenv(apiclient.LoginEnv, filepath.Join(t.TempDir(), "login.json"))
	if code, out, errs := runCLI(t, "", "login", "--api", f.URL, "--ca", f.caFile(t)); code != 0 {
		t.Fatalf("login: %d %q %q", code, out, errs)
	}
	for _, x := range []struct {
		args     string
		code     int
		out, err string
	}{
		{"images", 0, "docker.io/library/claude:dev", "not in the list: ghcr.io/acme/orca:1, the image of orca"},
		{"images add both:dev", 0, "docker.io/library/both:dev: ready, with antigravity, claude", "looking for the harnesses"},
		{"images remove both:dev --yes", 0, "docker.io/library/both:dev: removed", ""},
		{"images remove both:dev", 1, "", "nothing changed"}, // no answer to the question
		{"images add bad:dev", 1, "docker.io/library/bad:dev: refused (its image has no harness)", ""},
		{"images inspect claude:dev", 0, "docker.io/library/claude:dev: ready, with claude", ""},
		{"images remove claude:dev --yes", 1, "", "the image of repo-rw"},
		{"images inspect other:dev", 1, "", "no image docker.io/library/other:dev in the list"},
		{"images add", 2, "", "usage"},
		{"images forget claude:dev", 2, "", "usage"},
	} {
		if code, out, errs := runCLI(t, "", strings.Fields(x.args)...); code != x.code || !strings.Contains(out, x.out) || !strings.Contains(errs, x.err) {
			t.Errorf("%s: %d %q %q, want %d %q %q", x.args, code, out, errs, x.code, x.out, x.err)
		}
	}
}
