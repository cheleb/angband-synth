package fakeupstream

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// anthropic serves /v1/models (the static key in x-api-key, or a federated token as Bearer) and the federation
// token exchange.
func (f *Fake) anthropic(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/oauth/token":
		f.federate(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		if !f.anthropicAuth(r) {
			anthropicError(w, http.StatusUnauthorized, "authentication_error", "invalid x-api-key")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": []map[string]string{{"type": "model", "id": "claude-fake-1"}}, "has_more": false})
	default:
		anthropicError(w, http.StatusNotFound, "not_found_error", "Not found")
	}
}

func (f *Fake) anthropicAuth(r *http.Request) bool {
	if k := r.Header.Get("x-api-key"); k != "" {
		return f.cfg.APIKey != "" && k == f.cfg.APIKey
	}
	if r.Header.Get("Authorization") != "" {
		_, ok := f.lookup(credential(r), "anthropic")
		return ok
	}
	return false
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
	if in.FederationRuleID != f.cfg.FederationRuleID || in.OrganizationID != f.cfg.OrganizationID {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "unknown federation rule")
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
	tok := f.mint("sk-ant-oat01-fake-", issued{kind: "anthropic", expires: f.cfg.Now().Add(time.Hour)})
	writeJSON(w, http.StatusOK, map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": 3600})
}

func anthropicError(w http.ResponseWriter, code int, typ, msg string) {
	writeJSON(w, code, map[string]any{"type": "error", "error": map[string]string{"type": typ, "message": msg}})
}
