package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const grantsYAML = `
secrets:
  GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [github.com, api.github.com], surfaces: [authorization]}
runs:
  spike-1: {secrets: [GITHUB_TOKEN], hosts: [github.com, api.github.com, httpbin.org]}
  spike-3: {secrets: [], hosts: [api.github.com]}
`

func values(name string) (string, error) {
	if name == "GITHUB_TOKEN" {
		return real + "\n", nil
	}
	return "", errors.New("no such secret")
}

func TestParseGrants(t *testing.T) {
	p, err := ParseGrants([]byte(grantsYAML), values, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Secrets) != 1 || p.Secrets[0].Value != real {
		t.Fatalf("secrets not loaded/normalized: %+v", p.Secrets)
	}
	bad := map[string]string{
		"unknown field":           "secrets: {}\nruns: {}\nextra: 1\n",
		"run uses unknown secret": "secrets: {}\nruns: {r: {secrets: [NOPE], hosts: [x]}}\n",
		"missing surfaces":        "secrets: {S: {placeholder: ANGBAND_PH_S, hosts: [x]}}\n",
		"placeholder shape":       "secrets: {S: {placeholder: FOO, hosts: [x], surfaces: [authorization]}}\n",
		"unknown source type":     "secrets: {GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [x], surfaces: [authorization], source: {type: vault}}}\n",
	}
	for name, y := range bad {
		if _, err := ParseGrants([]byte(y), values, Sources{}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// A secret whose value can't be read is unavailable: requests using it are denied, others still work.
func TestUnavailableSecret(t *testing.T) {
	y := grantsYAML + "" // reuse runs; add a second secret without a value
	y = strings.Replace(y, "runs:", "  OTHER: {placeholder: ANGBAND_PH_OTHER, hosts: [api.github.com], surfaces: [authorization]}\nruns:", 1)
	y = strings.Replace(y, "spike-1: {secrets: [GITHUB_TOKEN]", "spike-1: {secrets: [GITHUB_TOKEN, OTHER]", 1)
	p, err := ParseGrants([]byte(y), values, Sources{})
	if err != nil {
		t.Fatalf("a missing value must not reject the policy: %v", err)
	}
	if d := Authorize(p, "spike-1", "api.github.com", map[string]string{"authorization": "Bearer ANGBAND_PH_GITHUB_TOKEN"}); !d.Allow {
		t.Fatalf("available secret must still work: %s", d.Reason)
	}
	d := Authorize(p, "spike-1", "api.github.com", map[string]string{"authorization": "Bearer ANGBAND_PH_OTHER"})
	if d.Allow || d.Leak || !strings.Contains(d.Reason, "credential unavailable") {
		t.Fatalf("unavailable secret: got allow=%v leak=%v %q", d.Allow, d.Leak, d.Reason)
	}
}

func TestParseGrantsExplicitFileSource(t *testing.T) {
	y := "secrets: {GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [x], surfaces: [authorization], source: {type: file}}}\n"
	if _, err := ParseGrants([]byte(y), values, Sources{}); err != nil {
		t.Fatalf("source type file must be accepted: %v", err)
	}
}

func TestAuthorize(t *testing.T) {
	p, err := ParseGrants([]byte(grantsYAML), values, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	ph := map[string]string{"authorization": "Bearer ANGBAND_PH_GITHUB_TOKEN"}
	none := map[string]string{"accept": "*/*"}
	cases := []struct {
		name, run, host string
		headers         map[string]string
		allow, leak     bool
	}{
		{"granted run, placeholder (T5)", "spike-1", "api.github.com", ph, true, false},
		{"unknown caller (T8b)", "", "api.github.com", ph, false, false},
		{"run without grant, placeholder (T8a)", "spike-2", "api.github.com", ph, false, false},
		{"run without grant, no placeholder (T8c)", "spike-2", "api.github.com", none, false, false},
		{"host not on run list (T8d)", "spike-3", "httpbin.org", none, false, false},
		{"host on run list, no secrets (T8d)", "spike-3", "api.github.com", none, true, false},
		{"run without the secret uses its placeholder", "spike-3", "api.github.com", ph, false, true},
		{"run host ok but secret host not (T11)", "spike-1", "httpbin.org", ph, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Authorize(p, c.run, c.host, c.headers)
			if d.Allow != c.allow || (!d.Allow && d.Leak != c.leak) {
				t.Fatalf("got allow=%v leak=%v (%s), want allow=%v leak=%v", d.Allow, d.Leak, d.Reason, c.allow, c.leak)
			}
		})
	}
	if d := Authorize(nil, "spike-1", "api.github.com", none); d.Allow {
		t.Fatal("nil policy must deny")
	}
}

type staticSource struct {
	v   string
	err error
}

func (s *staticSource) Value(context.Context) (string, error) { return s.v, s.err }

// Both sources side by side (T35, unit): a file secret and a federated secret, each only for its own run.
func TestBothSources(t *testing.T) {
	y := `
secrets:
  ANTHROPIC_API_KEY: {placeholder: ANGBAND_PH_ANTHROPIC_API_KEY, hosts: [api.anthropic.com], surfaces: [x-api-key], source: {type: file}}
  ANTHROPIC_FEDERATED:
    placeholder: ANGBAND_PH_ANTHROPIC_FEDERATED
    hosts: [api.anthropic.com]
    surfaces: [authorization]
    source: {type: anthropic-wif, federationRuleId: fdrl_01ABCDEFabcdef0123456789XY, organizationId: org-1, workspaceId: wrkspc_01JwQvzr7rXLA5AGx3HKfFUJ}
  BROKEN_WIF:
    placeholder: ANGBAND_PH_BROKEN_WIF
    hosts: [api.anthropic.com]
    surfaces: [authorization]
    source: {type: anthropic-wif, federationRuleId: __WIF_RULE_ID__, organizationId: __WIF_ORG_ID__}
runs:
  spike-1: {secrets: [ANTHROPIC_API_KEY], hosts: [api.anthropic.com]}
  spike-4: {secrets: [ANTHROPIC_FEDERATED, BROKEN_WIF], hosts: [api.anthropic.com]}
`
	file := func(name string) (string, error) {
		if name == "ANTHROPIC_API_KEY" {
			return "sk-ant-api-REAL", nil
		}
		return "", errors.New("no file")
	}
	var gotCfg WIFConfig
	sources := map[string]*staticSource{}
	newWIF := func(name string, cfg WIFConfig) CredentialSource {
		gotCfg = cfg
		s := &staticSource{v: "sk-ant-oat01-MINTED"}
		sources[name] = s
		return s
	}
	p, err := ParseGrants([]byte(y), file, Sources{WIF: newWIF})
	if err != nil {
		t.Fatal(err)
	}
	if gotCfg.FederationRuleID != "fdrl_01ABCDEFabcdef0123456789XY" || gotCfg.WorkspaceID != "wrkspc_01JwQvzr7rXLA5AGx3HKfFUJ" {
		t.Fatalf("wif config not passed through: %+v", gotCfg)
	}
	key := map[string]string{"x-api-key": "ANGBAND_PH_ANTHROPIC_API_KEY"}
	bearer := map[string]string{"authorization": "Bearer ANGBAND_PH_ANTHROPIC_FEDERATED"}
	if d := Authorize(p, "spike-1", "api.anthropic.com", key); !d.Allow || d.Set["x-api-key"] != "sk-ant-api-REAL" {
		t.Fatalf("file source: %+v", d)
	}
	if d := Authorize(p, "spike-4", "api.anthropic.com", bearer); !d.Allow || d.Set["authorization"] != "Bearer sk-ant-oat01-MINTED" {
		t.Fatalf("wif source: %+v", d)
	}
	if d := Authorize(p, "spike-4", "api.anthropic.com", key); d.Allow || !d.Leak {
		t.Fatalf("spike-4 must not use the static key: %+v", d)
	}
	if d := Authorize(p, "spike-1", "api.anthropic.com", bearer); d.Allow || !d.Leak {
		t.Fatalf("spike-1 must not use the federated secret: %+v", d)
	}
	d := Authorize(p, "spike-4", "api.anthropic.com", map[string]string{"authorization": "Bearer ANGBAND_PH_BROKEN_WIF"})
	if d.Allow || d.Leak || !strings.Contains(d.Reason, "credential unavailable") || !strings.Contains(d.Detail, "not configured") {
		t.Fatalf("unconfigured wif: %+v", d)
	}
	// A source error denies; the detail is kept for the log and never put in the reason sent to the caller.
	sources["ANTHROPIC_FEDERATED"].err = errors.New("token exchange: HTTP 401")
	sources["ANTHROPIC_FEDERATED"].v = ""
	d = Authorize(p, "spike-4", "api.anthropic.com", bearer)
	if d.Allow || strings.Contains(d.Reason, "401") || !strings.Contains(d.Detail, "401") {
		t.Fatalf("source error: %+v", d)
	}
}
