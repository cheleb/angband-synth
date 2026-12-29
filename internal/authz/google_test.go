package authz

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// googleSTS answers as Google's token endpoint: the provider "known" trusts us, "down" fails, "busy" says later, "odd"
// answers nonsense.
func googleSTS(t *testing.T, form *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		form.Store(r.PostForm)
		_, provider, _ := strings.Cut(r.PostForm.Get("audience"), "/providers/")
		switch provider {
		case "known":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ya29.x", "token_type": "Bearer", "expires_in": 3599})
		case "down":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "busy":
			w.WriteHeader(http.StatusTooManyRequests)
		case "tokenless":
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_target","error_description":"it doesn't exist"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A Google Cloud project is checked with one exchange, as Google documents it (step 18d1).
func TestGoogleProjectCheck(t *testing.T) {
	var form, aud atomic.Value
	var calls atomic.Int32
	srv := googleSTS(t, &form)
	c := &GoogleProjectChecker{Log: quiet(), Mint: minter(&calls, &aud), Client: srv.Client(), Now: time.Now, tokenURL: srv.URL}
	spec := func(provider string) v1alpha1.GoogleCloudProjectSpec {
		return v1alpha1.GoogleCloudProjectSpec{ProjectID: "acme-gemini", ProjectNumber: "100000000001", Pool: "angband", Provider: provider, Location: "global"}
	}
	for provider, want := range map[string]string{"known": GoogleProjectValid, "other": GoogleProjectRefused, "down": GoogleProjectUnreachable,
		"busy": GoogleProjectUnreachable, "tokenless": GoogleProjectUnreachable} {
		ok, reason, msg := c.Check(context.Background(), spec(provider))
		if reason != want || ok != (want == GoogleProjectValid) {
			t.Errorf("%s: %v %s (%s), want %s", provider, ok, reason, msg, want)
		}
		if want == GoogleProjectRefused && !strings.Contains(msg, "invalid_target") {
			t.Errorf("%s: %q doesn't have Google's answer", provider, msg)
		}
		if strings.Contains(msg, "ya29") || strings.Contains(msg, "jwt-") {
			t.Errorf("%s: a token in the status: %q", provider, msg)
		}
	}

	if ok, _, msg := c.Check(context.Background(), spec("known")); !ok {
		t.Fatal(msg)
	}
	const provider = "//iam.googleapis.com/projects/100000000001/locations/global/workloadIdentityPools/angband/providers/known"
	if aud.Load() != "https:"+provider {
		t.Errorf("the ServiceAccount token is for %v, want https:%s", aud.Load(), provider)
	}
	got := form.Load().(url.Values)
	for k, want := range map[string]string{"audience": provider, "grant_type": "urn:ietf:params:oauth:grant-type:token-exchange",
		"scope":                "https://www.googleapis.com/auth/cloud-platform",
		"requested_token_type": "urn:ietf:params:oauth:token-type:access_token", "subject_token_type": "urn:ietf:params:oauth:token-type:jwt"} {
		if len(got[k]) != 1 || got[k][0] != want {
			t.Errorf("%s: %v, want %s", k, got[k], want)
		}
	}
	if len(got["subject_token"]) != 1 || !strings.HasPrefix(got["subject_token"][0], "jwt-") {
		t.Errorf("subject_token: %v", got["subject_token"])
	}

	// IDs that would name something else are refused without a call.
	before := calls.Load()
	if _, reason, _ := c.Check(context.Background(), spec("known/../x")); reason != GoogleProjectRefused || calls.Load() != before {
		t.Errorf("a provider with a path: %s, %d tokens minted", reason, calls.Load()-before)
	}
}

// An accepted project stays accepted while Google can't be asked; a changed one is checked anew.
func TestGoogleProjectKeptWhenUnreachable(t *testing.T) {
	var form, aud atomic.Value
	var calls atomic.Int32
	srv := googleSTS(t, &form)
	project := func(generation int64) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": "acme", "generation": generation},
			"spec":     map[string]any{"projectId": "acme-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": "down", "location": "global"},
			"status": map[string]any{"conditions": []any{map[string]any{"type": "Accepted", "status": "True", "reason": "Valid", "message": "",
				"observedGeneration": int64(1), "lastTransitionTime": "2026-12-29T00:00:00Z"}}}}}
	}
	for generation, want := range map[int64]string{1: "Valid", 2: GoogleProjectUnreachable} {
		u := project(generation)
		dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{v1alpha1.GoogleCloudProjectResource: "GoogleCloudProjectList"}, u)
		c := &GoogleProjectChecker{Dyn: dyn, Log: quiet(), Mint: minter(&calls, &aud), Client: srv.Client(), Now: time.Now, tokenURL: srv.URL}
		c.Sync(context.Background(), u)
		got, err := dyn.Resource(v1alpha1.GoogleCloudProjectResource).Get(context.Background(), "acme", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if r := acceptedCondition(got)["reason"]; r != want {
			t.Errorf("generation %d: %v, want %s", generation, r, want)
		}
	}
}
