package fakeupstream

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// anthropic serves /v1/models, /v1/messages/count_tokens and /v1/messages (the static key in x-api-key, or a
// federated token as Bearer) and the federation token exchange.
func (f *Fake) anthropic(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == "/v1/oauth/token" {
		f.federate(w, r)
		return
	}
	ok, subscriber, org := f.anthropicAuth(r)
	if !ok {
		anthropicError(w, http.StatusUnauthorized, "authentication_error", "invalid x-api-key")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		writeJSON(w, http.StatusOK, map[string]any{"data": []map[string]string{{"type": "model", "id": "claude-fake-1"}}, "has_more": false})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/messages/count_tokens":
		n, err := io.Copy(io.Discard, io.LimitReader(r.Body, 32<<20))
		if err != nil {
			anthropicError(w, http.StatusBadRequest, "invalid_request_error", "unreadable body")
			return
		}
		out := map[string]any{"input_tokens": n/4 + 1}
		if subscriber != "" {
			out["subscriber"] = subscriber // whose subscription answered: the tests tell users' values apart
		}
		if org != "" {
			out["organization"] = org // whose federated token: the tests tell Anthropic organizations apart (16b)
		}
		writeJSON(w, http.StatusOK, out)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/messages":
		f.messages(w, r)
	default:
		anthropicError(w, http.StatusNotFound, "not_found_error", "Not found")
	}
}

// StreamDelay is how long the fake takes per output token when streaming: max_tokens sets the stream's length,
// so tests can ask for a short stream (800 tokens: 1.6 s) or a long one (12000: 24 s, past proxy idle timeouts).
var StreamDelay = 2 * time.Millisecond

// messages answers with "ok", streamed as server-sent events (one delta per 10 tokens) when asked.
func (f *Fake) messages(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
		Stream    bool   `json:"stream"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&in); err != nil || in.MaxTokens <= 0 {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "max_tokens: required")
		return
	}
	msg := map[string]any{"id": "msg_fake", "type": "message", "role": "assistant", "model": in.Model,
		"content": []map[string]string{{"type": "text", "text": "ok"}}, "stop_reason": "end_turn"}
	if !in.Stream {
		writeJSON(w, http.StatusOK, msg)
		return
	}
	fl, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	event := func(name string, data any) bool {
		b, _ := json.Marshal(data)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b); err != nil {
			return false
		}
		if fl != nil {
			fl.Flush()
		}
		return true
	}
	event("message_start", map[string]any{"type": "message_start", "message": msg})
	event("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
	for i := 0; i < in.MaxTokens; i += 10 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(10 * StreamDelay):
		}
		if !event("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": strconv.Itoa(i) + " "}}) {
			return
		}
	}
	event("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	event("message_delta", map[string]any{"type": "message_delta", "delta": map[string]string{"stop_reason": "end_turn"}})
	event("message_stop", map[string]string{"type": "message_stop"})
}

// anthropicAuth says whether the request is authenticated and, for a subscription's token, whose it is, or for a
// federated one, which organization it was exchanged for.
func (f *Fake) anthropicAuth(r *http.Request) (ok bool, subscriber, org string) {
	if k := r.Header.Get("x-api-key"); k != "" {
		return f.cfg.APIKey != "" && k == f.cfg.APIKey, "", ""
	}
	if r.Header.Get("Authorization") != "" {
		c := credential(r)
		if who, ok := f.cfg.Subscriptions[c]; ok && c != "" { // a subscription's token: static, never minted here
			return true, who, ""
		}
		t, ok := f.lookup(c, "anthropic")
		return ok, "", t.owner
	}
	return false, "", ""
}

// federate is the jwt-bearer exchange: the assertion must be signed by the cluster (its JWKS), for this issuer,
// subject and audience, and name the configured federation rule and organization.
func (f *Fake) federate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		GrantType        string `json:"grant_type"`
		Assertion        string `json:"assertion"`
		FederationRuleID string `json:"federation_rule_id"`
		OrganizationID   string `json:"organization_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil || in.GrantType != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "unsupported grant")
		return
	}
	org, known := f.cfg.Federations[in.FederationRuleID]
	if in.FederationRuleID == f.cfg.FederationRuleID {
		org, known = f.cfg.OrganizationID, true
	}
	if !known {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "unknown federation rule")
		return
	}
	if in.OrganizationID != org { // Anthropic's answer to a well-formed but wrong organization
		anthropicError(w, http.StatusUnauthorized, "authentication_error", "assertion rejected")
		return
	}
	if f.cfg.JWKS == nil {
		anthropicError(w, http.StatusUnauthorized, "authentication_error", "no issuer keys")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	c, err := verifyRS256(in.Assertion, func(kid string) (*rsa.PublicKey, error) { return f.cfg.JWKS.Key(ctx, kid) }, f.cfg.Now())
	if err != nil || c.Iss != f.cfg.Issuer || c.Sub != f.cfg.Subject || !contains(c.audiences(), f.cfg.Audience) {
		anthropicError(w, http.StatusUnauthorized, "authentication_error", "assertion rejected")
		return
	}
	tok := f.mint("sk-ant-oat01-fake-", issued{kind: "anthropic", owner: org, expires: f.cfg.Now().Add(time.Hour)})
	writeJSON(w, http.StatusOK, map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": 3600})
}

func anthropicError(w http.ResponseWriter, code int, typ, msg string) {
	writeJSON(w, code, map[string]any{"type": "error", "error": map[string]string{"type": typ, "message": msg}})
}
