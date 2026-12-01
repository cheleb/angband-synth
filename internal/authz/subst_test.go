package authz

import (
	"encoding/base64"
	"strings"
	"testing"
)

const real = "github_pat_REALVALUE"

func gh() *Secret {
	return &Secret{
		Name: "GITHUB_TOKEN", Placeholder: "ANGBAND_PH_GITHUB_TOKEN", Value: real + "\n",
		Hosts: []string{"github.com", "api.github.com"}, Surfaces: []string{"authorization"},
	}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestDecide(t *testing.T) {
	granted := map[string]bool{"GITHUB_TOKEN": true}
	cases := []struct {
		name      string
		headers   map[string]string
		host      string
		granted   map[string]bool
		known     []*Secret
		wantAllow bool
		wantLeak  bool
		wantAuth  string // expected authorization after substitution ("" = header not set)
	}{
		{name: "bearer substituted", host: "api.github.com", granted: granted,
			headers:   map[string]string{"authorization": "Bearer ANGBAND_PH_GITHUB_TOKEN"},
			wantAllow: true, wantAuth: "Bearer " + real},
		{name: "gh 'token' scheme substituted", host: "api.github.com", granted: granted,
			headers:   map[string]string{"authorization": "token ANGBAND_PH_GITHUB_TOKEN"},
			wantAllow: true, wantAuth: "token " + real},
		{name: "basic (git) decoded, substituted, re-encoded", host: "github.com", granted: granted,
			headers:   map[string]string{"authorization": "Basic " + b64("x-access-token:ANGBAND_PH_GITHUB_TOKEN")},
			wantAllow: true, wantAuth: "Basic " + b64("x-access-token:"+real)},
		{name: "custom prefixed placeholder", host: "api.github.com", granted: granted,
			known:     []*Secret{{Name: "GITHUB_TOKEN", Placeholder: "ghp_ANGBAND_PH_GITHUB_TOKEN", Value: real, Hosts: []string{"api.github.com"}, Surfaces: []string{"authorization"}}},
			headers:   map[string]string{"authorization": "token ghp_ANGBAND_PH_GITHUB_TOKEN"},
			wantAllow: true, wantAuth: "token " + real},
		{name: "no placeholder: allowed unchanged", host: "api.github.com", granted: granted,
			headers:   map[string]string{"authorization": "Bearer something-else", "accept": "*/*"},
			wantAllow: true},
		{name: "leak: wrong host (T11)", host: "httpbin.org", granted: granted,
			headers:  map[string]string{"authorization": "Bearer ANGBAND_PH_GITHUB_TOKEN"},
			wantLeak: true},
		{name: "leak: wrong host inside basic", host: "httpbin.org", granted: granted,
			headers:  map[string]string{"authorization": "Basic " + b64("u:ANGBAND_PH_GITHUB_TOKEN")},
			wantLeak: true},
		{name: "leak: not an allowed surface (T12)", host: "api.github.com", granted: granted,
			headers:  map[string]string{"x-foo": "ANGBAND_PH_GITHUB_TOKEN"},
			wantLeak: true},
		{name: "leak: placeholder in URL", host: "api.github.com", granted: granted,
			headers:  map[string]string{":path": "/search?q=ANGBAND_PH_GITHUB_TOKEN"},
			wantLeak: true},
		{name: "leak: not granted (T8)", host: "api.github.com", granted: map[string]bool{},
			headers:  map[string]string{"authorization": "Bearer ANGBAND_PH_GITHUB_TOKEN"},
			wantLeak: true},
		{name: "unknown placeholder denied", host: "api.github.com", granted: granted,
			headers:  map[string]string{"authorization": "Bearer ANGBAND_PH_OPENAI_KEY"},
			wantLeak: true},
		{name: "case-insensitive basic scheme", host: "github.com", granted: granted,
			headers:   map[string]string{"authorization": "basic " + b64("x:ANGBAND_PH_GITHUB_TOKEN")},
			wantAllow: true, wantAuth: "basic " + b64("x:"+real)},
		{name: "host with trailing dot and caps", host: "API.GitHub.com.", granted: granted,
			headers:   map[string]string{"authorization": "Bearer ANGBAND_PH_GITHUB_TOKEN"},
			wantAllow: true, wantAuth: "Bearer " + real},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			known := c.known
			if known == nil {
				known = []*Secret{gh()}
			}
			d := Decide(c.headers, c.host, known, c.granted)
			if d.Allow != c.wantAllow {
				t.Fatalf("allow=%v want %v (reason %q)", d.Allow, c.wantAllow, d.Reason)
			}
			if !d.Allow && d.Leak != c.wantLeak {
				t.Fatalf("leak=%v want %v", d.Leak, c.wantLeak)
			}
			if got := d.Set["authorization"]; got != c.wantAuth {
				t.Fatalf("authorization=%q want %q", got, c.wantAuth)
			}
			if !d.Allow && strings.Contains(d.Reason, real) {
				t.Fatalf("reason leaks the real value: %q", d.Reason)
			}
		})
	}
}

func TestStripPort(t *testing.T) {
	for in, want := range map[string]string{"api.github.com:443": "api.github.com", "github.com": "github.com", "[::1]:443": "[::1]", "[::1]": "[::1]"} {
		if got := StripPort(in); got != want {
			t.Errorf("StripPort(%q)=%q want %q", in, got, want)
		}
	}
}
