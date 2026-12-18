//go:build e2e

package e2e

import (
	"crypto/rand"
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Phase 8, step 10d: the user's own settings in the web UI (T135). Carol's, who has no personal value: she has none
// again after it (T117b).
func TestWebSettings(t *testing.T) {
	const key = "CLAUDE_OAUTH"
	c := apiConnect(t)
	apiUser(t, c, "e2e-carol", carolID)
	synced := "angband-user-" + carolID + "-claude-oauth"
	stored := func() string {
		s, err := E.kc.CoreV1().Secrets("angband-user-secrets").Get(bg(t), synced, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(s.Data[key])
	}
	if stored() != "" {
		t.Fatal("the control: Carol has a value already")
	}
	// No real subscription: only where it goes is tested.
	value := "t135-" + rand.Text()
	carol, stranger := newBrowser(t, c), newBrowser(t, c)
	carol.login(t, "e2e-carol", "")
	since := time.Now()
	t.Cleanup(func() {
		carol.call(t, nethttp.MethodDelete, "/api/settings/secrets/"+key, "")
		carol.call(t, nethttp.MethodPut, "/api/settings/credentials", `{"credentials":{}}`)
		if !eventually(2*time.Minute, 2*time.Second, func() bool { return stored() == "" }) {
			t.Error("Carol's value is still there: T117b needs her without one")
		}
	})

	type secret struct {
		Name     string   `json:"name"`
		StoredAt string   `json:"storedAt"`
		UsedBy   []string `json:"usedBy"`
	}
	type provider struct {
		Name   string `json:"name"`
		Chosen string `json:"chosen"`
	}
	type settings struct {
		Providers []provider `json:"providers"`
		Secrets   []secret   `json:"secrets"`
	}
	read := func(t *testing.T) settings {
		t.Helper()
		r := carol.call(t, nethttp.MethodGet, "/api/settings", "")
		var s settings
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &s) != nil {
			t.Fatalf("Carol's settings: %s", r)
		}
		return s
	}
	claude := func(s settings) secret {
		for _, x := range s.Secrets {
			if x.Name == key {
				return x
			}
		}
		t.Fatalf("no %s in %+v", key, s.Secrets)
		return secret{}
	}

	t.Run("T135a stored from the page, the value reaches the store, and the page only learns when", func(t *testing.T) {
		if s := claude(read(t)); s.StoredAt != "" || len(s.UsedBy) == 0 {
			t.Fatalf("before: %+v", s)
		}
		b, _ := json.Marshal(map[string]string{"value": value})
		if r := carol.call(t, nethttp.MethodPut, "/api/settings/secrets/"+key, string(b)); r.code != nethttp.StatusOK {
			t.Fatalf("storing: %s", r)
		}
		if s := claude(read(t)); s.StoredAt == "" {
			t.Errorf("after: %+v", s)
		}
		if !eventually(2*time.Minute, 2*time.Second, func() bool { return stored() == value }) {
			t.Error("the value never reached Carol's secret in the cluster")
		}
	})

	t.Run("T135b a stored value isn't in any answer, nor in angband-web's or angband-api's log", func(t *testing.T) {
		if strings.Contains(carol.got.String(), value) {
			t.Error("an answer of the web UI holds the value")
		}
		web, api := E.logs(t, webNS, "app=angband-web", since), E.logs(t, apiNS, "app=angband-api", since)
		if !strings.Contains(web, "personal secret "+key+": stored by") {
			t.Error("angband-web's log has no word of it being stored")
		}
		if strings.Contains(web, value) || strings.Contains(api, value) {
			t.Error("a log holds the value")
		}
	})

	t.Run("T135c a default credential chosen here is the API's, and the start form's", func(t *testing.T) {
		if r := carol.call(t, nethttp.MethodPut, "/api/settings/credentials", `{"credentials":{"anthropic":"personal"}}`); r.code != nethttp.StatusOK {
			t.Fatalf("choosing: %s", r)
		}
		if r := carol.call(t, nethttp.MethodPut, "/api/settings/credentials", `{"credentials":{"anthropic":"borrowed"}}`); r.code != nethttp.StatusBadRequest {
			t.Errorf("a choice the cluster doesn't offer: %s", r)
		}
		r := carol.call(t, nethttp.MethodGet, "/api/agent-choices", "")
		var choices settings
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &choices) != nil {
			t.Fatalf("the start form's choices: %s", r)
		}
		for _, p := range append(read(t).Providers, choices.Providers...) {
			if p.Name == "anthropic" && p.Chosen != "personal" {
				t.Errorf("anthropic: %q", p.Chosen)
			}
		}
		me := c.call(t, nethttp.MethodGet, "/me", c.token(t, "e2e-carol", carolID), nil)
		if me.code != nethttp.StatusOK || !strings.Contains(string(me.body), `"anthropic":"personal"`) {
			t.Errorf("angband-api's /me: %d %s", me.code, trunc(string(me.body), 200))
		}
	})

	t.Run("T135d nobody else changes them: another site's page, nor a stranger", func(t *testing.T) {
		b, _ := json.Marshal(map[string]string{"value": "t135-not-hers"})
		if r := carol.call(t, nethttp.MethodPut, "/api/settings/secrets/"+key, string(b), "Origin", "https://evil.example"); r.code != nethttp.StatusForbidden {
			t.Errorf("another site's page: %s", r)
		}
		if r := stranger.call(t, nethttp.MethodPut, "/api/settings/secrets/"+key, string(b)); r.code != nethttp.StatusUnauthorized {
			t.Errorf("a stranger: %s", r)
		}
		if stored() != value {
			t.Error("Carol's value changed")
		}
	})

	t.Run("T135e deleted from the page, it leaves the cluster", func(t *testing.T) {
		if r := carol.call(t, nethttp.MethodDelete, "/api/settings/secrets/"+key, ""); r.code != nethttp.StatusOK {
			t.Fatalf("deleting: %s", r)
		}
		if s := claude(read(t)); s.StoredAt != "" {
			t.Errorf("after: %+v", s)
		}
		if !eventually(2*time.Minute, 2*time.Second, func() bool { return stored() == "" }) {
			t.Error("Carol's secret is still in the cluster")
		}
	})
}
