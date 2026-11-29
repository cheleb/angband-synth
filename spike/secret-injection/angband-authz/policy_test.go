package main

import (
	"errors"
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
	p, err := ParseGrants([]byte(grantsYAML), values)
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
		"missing value":           "secrets: {OTHER: {placeholder: ANGBAND_PH_OTHER, hosts: [x], surfaces: [authorization]}}\n",
	}
	for name, y := range bad {
		if _, err := ParseGrants([]byte(y), values); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAuthorize(t *testing.T) {
	p, err := ParseGrants([]byte(grantsYAML), values)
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
