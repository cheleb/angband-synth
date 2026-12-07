package authz

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// Injected secrets (plans/phase-7f-artifact-cache.md, decision 13): a corporate repository manager's read account,
// set by angband-authz on the way out; the agent never holds anything of it.
const injectCatalog = `
secrets:
  GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [github.com], surfaces: [authorization]}
  MIRROR_READ: {hosts: [repo1.maven.org, repo.maven.apache.org], inject: {header: Authorization, scheme: basic}}
  MIRROR_TOKEN: {hosts: [repo.scala-sbt.org], inject: {header: X-Token, scheme: none}}
`

func injectValues(name string) (string, error) {
	switch name {
	case "GITHUB_TOKEN":
		return real, nil
	case "MIRROR_READ":
		return "reader:s3cret\n", nil
	case "MIRROR_TOKEN":
		return "tok", nil
	}
	return "", errors.New("no such secret")
}

func injectPolicy(t *testing.T, catalog string) *Policy {
	t.Helper()
	p, err := ParseGrants([]byte(catalog), injectValues, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInject(t *testing.T) {
	p := injectPolicy(t, injectCatalog)
	all := map[string]bool{"GITHUB_TOKEN": true, "MIRROR_READ": true, "MIRROR_TOKEN": true}
	basic := "Basic " + b64("reader:s3cret")

	for name, c := range map[string]struct {
		host    string
		headers map[string]string
		granted map[string]bool
		want    map[string]string // the headers set; nil: none
		used    string
	}{
		"set on its host": {"repo1.maven.org", map[string]string{":path": "/maven2/x.jar"}, all,
			map[string]string{"authorization": basic}, "MIRROR_READ"},
		"on each of its hosts": {"repo.maven.apache.org", map[string]string{}, all,
			map[string]string{"authorization": basic}, "MIRROR_READ"},
		"overwriting the agent's own header": {"repo1.maven.org", map[string]string{"authorization": "Basic " + b64("agent:guess")}, all,
			map[string]string{"authorization": basic}, "MIRROR_READ"},
		"overwriting a substitution in the same header": {"repo1.maven.org", map[string]string{"authorization": "Bearer ANGBAND_PH_GITHUB_TOKEN"},
			map[string]bool{"MIRROR_READ": true, "GITHUB_TOKEN": true}, nil, ""}, // GITHUB_TOKEN isn't for this host: a leak, denied below
		"scheme none, another header": {"repo.scala-sbt.org", map[string]string{}, all,
			map[string]string{"x-token": "tok"}, "MIRROR_TOKEN"},
		"not granted: nothing set": {"repo1.maven.org", map[string]string{}, map[string]bool{"GITHUB_TOKEN": true},
			map[string]string{}, ""},
		"not its host: nothing set": {"github.com", map[string]string{"authorization": "token ANGBAND_PH_GITHUB_TOKEN"}, all,
			map[string]string{"authorization": "token " + real}, "GITHUB_TOKEN"},
	} {
		t.Run(name, func(t *testing.T) {
			d := Decide(c.headers, c.host, p.Secrets, c.granted)
			if c.want == nil {
				if d.Allow || d.Code != DenySecretWrongHost {
					t.Fatalf("%+v, want a wrong-host leak", d)
				}
				return
			}
			if !d.Allow {
				t.Fatalf("denied: %+v", d)
			}
			if len(d.Set) != len(c.want) {
				t.Errorf("set %v, want %v", d.Set, c.want)
			}
			for k, v := range c.want {
				if d.Set[k] != v {
					t.Errorf("%s = %q, want %q", k, d.Set[k], v)
				}
			}
			if strings.Join(d.Used, ",") != c.used {
				t.Errorf("used %v, want %s", d.Used, c.used)
			}
		})
	}
}

// An injected secret has no placeholder: an empty one must never "match" a header (strings.Contains(x, "") is true).
func TestInjectHasNoPlaceholderToMatch(t *testing.T) {
	p := injectPolicy(t, injectCatalog)
	d := Decide(map[string]string{"x-anything": "hello ANGBAND_PH_NOPE"}, "repo1.maven.org", p.Secrets, map[string]bool{"MIRROR_READ": true})
	if d.Allow || d.Code != DenyUnknownPlaceholder {
		t.Errorf("%+v, want an unknown placeholder", d)
	}
	d = Decide(map[string]string{"x-anything": "plain"}, "github.com", p.Secrets, map[string]bool{"MIRROR_READ": true})
	if !d.Allow || len(d.Set) != 0 {
		t.Errorf("%+v, want allowed unchanged", d)
	}
}

func TestInjectDenied(t *testing.T) {
	// Two secrets setting one header for one host: ambiguous, denied.
	p := injectPolicy(t, injectCatalog+`  MIRROR_OTHER: {hosts: ["repo1.*"], inject: {header: authorization, scheme: bearer}}
`)
	d := Decide(nil, "repo1.maven.org", p.Secrets, map[string]bool{"MIRROR_READ": true, "MIRROR_OTHER": true})
	if d.Allow || d.Code != DenyCredentialUnavailable || !strings.Contains(d.Reason, "both set header authorization") {
		t.Errorf("%+v", d)
	}
	// No value: denied, not sent without the credential.
	p = injectPolicy(t, `secrets: {MIRROR_GONE: {hosts: [repo1.maven.org], inject: {header: authorization, scheme: basic}}}`)
	d = Decide(nil, "repo1.maven.org", p.Secrets, map[string]bool{"MIRROR_GONE": true})
	if d.Allow || d.Code != DenyCredentialUnavailable {
		t.Errorf("%+v", d)
	}
}

// Through Authorize: the grant's host list still comes first.
func TestInjectNeedsTheHostInTheGrant(t *testing.T) {
	p := injectPolicy(t, injectCatalog)
	g := &AgentGrant{}
	g.Spec.Secrets = []string{"MIRROR_READ"}
	g.Spec.Hosts = []string{"github.com"}
	if d := Authorize(p, g, time.Now(), "a1", "repo1.maven.org", nil); d.Allow || d.Code != DenyHostNotAllowed || len(d.Set) != 0 {
		t.Errorf("%+v", d)
	}
	g.Spec.Hosts = append(g.Spec.Hosts, "repo1.maven.org")
	if d := Authorize(p, g, time.Now(), "a1", "repo1.maven.org", nil); !d.Allow || d.Set["authorization"] == "" {
		t.Errorf("control: %+v", d)
	}
}

func TestInjectCatalogErrors(t *testing.T) {
	for name, c := range map[string]string{
		"with a placeholder":  `{placeholder: ANGBAND_PH_X, hosts: [h], inject: {header: authorization, scheme: basic}}`,
		"with surfaces":       `{hosts: [h], surfaces: [authorization], inject: {header: authorization, scheme: basic}}`,
		"without hosts":       `{inject: {header: authorization, scheme: basic}}`,
		"an unknown scheme":   `{hosts: [h], inject: {header: authorization, scheme: digest}}`,
		"no scheme":           `{hosts: [h], inject: {header: authorization}}`,
		"a pseudo-header":     `{hosts: [h], inject: {header: ":authority", scheme: none}}`,
		"host":                `{hosts: [h], inject: {header: Host, scheme: none}}`,
		"a header with space": `{hosts: [h], inject: {header: "x y", scheme: none}}`,
		"a minted source":     `{hosts: [h], inject: {header: authorization, scheme: bearer}, source: {type: anthropic-wif}}`,
	} {
		if _, err := ParseGrants([]byte("secrets: {S: "+c+"}"), injectValues, Sources{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
