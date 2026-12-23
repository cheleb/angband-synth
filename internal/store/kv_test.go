package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// KV writes a value where External Secrets reads it, tells when, and deletes every version, without asking for the data;
// GetKV alone reads a value.
func TestKV(t *testing.T) {
	const path = "test/users/u1/CLAUDE_OAUTH"
	var value, meta string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch op := r.Method + " " + r.URL.Path; op {
		case "POST /v1/auth/kubernetes/login":
			fmt.Fprint(w, `{"auth":{"client_token":"tok","lease_duration":600}}`)
		case "POST /v1/angband/data/" + path:
			var in struct{ Data struct{ Value string } }
			_ = json.NewDecoder(r.Body).Decode(&in)
			value = in.Data.Value
			fmt.Fprint(w, `{"data":{"created_time":"2026-12-12T10:00:00.5Z","version":3}}`)
		case "GET /v1/angband/data/test/api/OWN":
			fmt.Fprint(w, `{"data":{"data":{"value":"ours"},"metadata":{"version":2}}}`)
		case "GET /v1/angband/data/test/api/ODD":
			fmt.Fprint(w, `{"data":{"data":{"other":"x"}}}`)
		case "GET /v1/angband/data/test/api/NONE":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"errors":[]}`)
		case "GET /v1/angband/metadata/" + path:
			if meta == "" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[]}`)
				return
			}
			fmt.Fprint(w, meta)
		case "DELETE /v1/angband/metadata/" + path:
			value = ""
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("asked %s", op)
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(srv.Close)
	c := &Client{Addr: srv.URL, Mount: "angband", Role: "r", Audience: "openbao", HTTP: srv.Client(),
		JWT: func(context.Context, string) (string, error) { return "jwt", nil }}
	ctx, want := context.Background(), time.Date(2026, 12, 12, 10, 0, 0, 5e8, time.UTC)
	if at, err := c.PutKV(ctx, path, "v1"); err != nil || !at.Equal(want) || value != "v1" {
		t.Fatalf("put: %v %v, stored %q", at, err, value)
	}
	version := func(extra string) string {
		return `{"data":{"current_version":3,"versions":{"2":{"created_time":"2026-01-01T00:00:00Z","deletion_time":"","destroyed":false},
			"3":{"created_time":"2026-12-12T10:00:00.5Z",` + extra + `}}}}`
	}
	for m, stored := range map[string]bool{"": false, version(`"deletion_time":"","destroyed":false`): true,
		version(`"deletion_time":"2026-12-12T11:00:00Z","destroyed":false`): false, version(`"deletion_time":"","destroyed":true`): false,
		`{"data":{"current_version":0,"versions":{}}}`: false} {
		meta = m
		at, err := c.KVUpdated(ctx, path)
		if stored && (err != nil || !at.Equal(want)) || !stored && !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v %v, want stored: %v", strings.Join(strings.Fields(m), ""), at, err, stored)
		}
	}
	if v, err := c.GetKV(ctx, "test/api/OWN"); v != "ours" || err != nil {
		t.Errorf("get: %q %v", v, err)
	}
	for _, k := range []string{"NONE", "ODD"} {
		if v, err := c.GetKV(ctx, "test/api/"+k); v != "" || !errors.Is(err, ErrNotFound) {
			t.Errorf("get %s: %q %v", k, v, err)
		}
	}
	if err := c.DeleteKV(ctx, path); err != nil || value != "" {
		t.Errorf("delete: %v, left %q", err, value)
	}
}
