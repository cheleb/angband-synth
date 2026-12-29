package fakeupstream

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// googleSTS is Google's token exchange (plans/antigravity-harness.md, step 18d1), POST /v1/token: the subject token must
// be signed by the cluster (its JWKS), for this issuer and subject, and for the provider the exchange names, which must be
// one the fake knows. An unknown provider's answer is
// Google's own (seen 2026-12-29); the others have its shape.
func (f *Fake) googleSTS(w http.ResponseWriter, r *http.Request) {
	refuse := func(code int, typ, msg string) {
		writeJSON(w, code, map[string]string{"error": typ, "error_description": msg})
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if r.Method != http.MethodPost || r.URL.Path != "/v1/token" || r.ParseForm() != nil {
		refuse(http.StatusNotFound, "not_found", "fake upstream: "+r.Method+" "+r.URL.Path)
		return
	}
	p := r.PostForm
	if p.Get("grant_type") != "urn:ietf:params:oauth:grant-type:token-exchange" ||
		p.Get("requested_token_type") != "urn:ietf:params:oauth:token-type:access_token" ||
		p.Get("subject_token_type") != "urn:ietf:params:oauth:token-type:jwt" || p.Get("scope") != "https://www.googleapis.com/auth/cloud-platform" {
		refuse(http.StatusBadRequest, "invalid_request", "Invalid value for one of the exchange's fields.")
		return
	}
	provider, ok := strings.CutPrefix(p.Get("audience"), "//iam.googleapis.com/")
	project, known := f.cfg.GoogleProviders[provider]
	if !ok || !known {
		refuse(http.StatusBadRequest, "invalid_target", "The target service indicated by the \"audience\" parameters is invalid. This might either be because the pool or provider is disabled or deleted or because it doesn't exist.")
		return
	}
	if f.cfg.JWKS == nil {
		refuse(http.StatusBadRequest, "invalid_grant", "no issuer keys")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	c, err := verifyRS256(p.Get("subject_token"), func(kid string) (*rsa.PublicKey, error) { return f.cfg.JWKS.Key(ctx, kid) }, f.cfg.Now())
	if err != nil || c.Iss != f.cfg.Issuer || c.Sub != f.cfg.Subject || !contains(c.audiences(), "https:"+p.Get("audience")) {
		refuse(http.StatusBadRequest, "invalid_grant", "The subject token is rejected.")
		return
	}
	tok := f.mint("ya29.fake-", issued{kind: "google", owner: project, expires: f.cfg.Now().Add(time.Hour)})
	writeJSON(w, http.StatusOK, map[string]any{"access_token": tok, "issued_token_type": "urn:ietf:params:oauth:token-type:access_token", "token_type": "Bearer", "expires_in": 3599})
}

// vertex is Gemini on Vertex AI as agy calls it (18d2): a token the fake exchanged, for the project it's from. Its answer names
// that project: the tests tell organizations apart.
func (f *Fake) vertex(w http.ResponseWriter, r *http.Request) {
	t, ok := f.lookup(credential(r), "google")
	if !ok {
		geminiError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Request had invalid authentication credentials.")
		return
	}
	at, call, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/projects/"), "/locations/global/publishers/google/models/")
	if at != t.owner {
		geminiError(w, http.StatusForbidden, "PERMISSION_DENIED", "Permission 'aiplatform.endpoints.predict' denied on resource (or it may not exist).")
		return
	}
	model, method, _ := strings.Cut(call, ":")
	answer := map[string]any{
		"candidates":   []any{map[string]any{"index": 0, "finishReason": "STOP", "content": map[string]any{"role": "model", "parts": []any{map[string]string{"text": "PONG"}}}}},
		"modelVersion": model, "project": t.owner,
	}
	switch {
	case r.Method == http.MethodPost && method == "generateContent":
		writeJSON(w, http.StatusOK, answer)
	case r.Method == http.MethodPost && method == "streamGenerateContent":
		b, _ := json.Marshal(answer)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\r\n\r\n", b)
	default:
		geminiError(w, http.StatusNotFound, "NOT_FOUND", "fake upstream: "+r.Method+" "+r.URL.Path)
	}
}
