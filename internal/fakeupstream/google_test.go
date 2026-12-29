package fakeupstream

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const googleProvider = "projects/100000000001/locations/global/workloadIdentityPools/angband/providers/fake"

// The fake exchanges only this cluster's angband-authz's token, for a provider it knows (step 18d1).
func TestGoogleSTS(t *testing.T) {
	f := testFake(t, "")
	now := time.Now()
	const aud = "//iam.googleapis.com/" + googleProvider
	claims := func(k string, v any) map[string]any {
		m := map[string]any{"iss": "https://kubernetes.default.svc.cluster.local", "sub": "system:serviceaccount:angband-egress:angband-authz",
			"aud": []string{"https:" + aud}, "iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()}
		if k != "" {
			m[k] = v
		}
		return m
	}
	for name, c := range map[string]struct {
		aud, token string
		want       int
		err        string
	}{
		"valid":             {aud, signJWT(t, clusterKey, "k1", claims("", nil)), 200, ""},
		"another provider":  {aud + "x", signJWT(t, clusterKey, "k1", claims("", nil)), 400, "invalid_target"},
		"other key":         {aud, signJWT(t, otherKey, "k1", claims("", nil)), 400, "invalid_grant"},
		"wrong subject":     {aud, signJWT(t, clusterKey, "k1", claims("sub", "system:serviceaccount:x:y")), 400, "invalid_grant"},
		"Anthropic's token": {aud, signJWT(t, clusterKey, "k1", claims("aud", "https://api.anthropic.com")), 400, "invalid_grant"},
		"wrong issuer":      {aud, signJWT(t, clusterKey, "k1", claims("iss", "https://evil")), 400, "invalid_grant"},
		"expired":           {aud, signJWT(t, clusterKey, "k1", claims("exp", now.Add(-time.Minute).Unix())), 400, "invalid_grant"},
	} {
		form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:token-exchange"}, "audience": {c.aud},
			"scope": {"https://www.googleapis.com/auth/cloud-platform"}, "requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
			"subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"}, "subject_token": {c.token}}
		req := httptest.NewRequest("POST", "https://sts.googleapis.com/v1/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		f.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if rec.Code != c.want || (c.err != "" && out["error"] != c.err) || (c.want == 200 && (out["access_token"] == "" || out["token_type"] != "Bearer")) {
			t.Errorf("%s: %d %v, want %d %s", name, rec.Code, out, c.want, c.err)
		}
	}
}

// Vertex AI takes a token the fake exchanged, for its own project only (18d2).
func TestVertex(t *testing.T) {
	f := testFake(t, "")
	tok := f.mint("ya29.fake-", issued{kind: "google", owner: "acme-gemini", expires: time.Now().Add(time.Hour)})
	at := func(project string) string {
		return "https://aiplatform.googleapis.com/v1/projects/" + project + "/locations/global/publishers/google/models/m:generateContent"
	}
	if code, out := do(t, f, "POST", at("acme-gemini"), "Bearer "+tok, map[string]any{}); code != 200 || out["project"] != "acme-gemini" {
		t.Errorf("its project: %d %v", code, out)
	}
	if code, _ := do(t, f, "POST", at("other-gemini"), "Bearer "+tok, map[string]any{}); code != 403 {
		t.Errorf("another project: %d, want 403", code)
	}
	if code, _ := do(t, f, "POST", at("acme-gemini"), "Bearer ANGBAND_PH_GOOGLE_FEDERATED", map[string]any{}); code != 401 {
		t.Errorf("a placeholder: %d, want 401", code)
	}
}
