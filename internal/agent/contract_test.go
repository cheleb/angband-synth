package agent

import (
	"strings"
	"testing"
)

func TestContractVersion(t *testing.T) {
	for name, c := range map[string]struct {
		code    int
		content string
		ok      bool
		want    string
	}{
		"version 1":                 {0, "1", true, "version 1"},
		"surrounding space":         {0, " 1\n", true, "version 1"},
		"no file":                   {1, "", false, "declares no agent image contract"},
		"an unsupported version":    {0, "99", false, "follows contract version 99; this angband supports 1"},
		"not a number":              {0, "one", false, "unreadable contract version"},
		"an empty file":             {0, "", false, "unreadable contract version"},
		"a long, unreadable string": {0, strings.Repeat("x", 100), false, "…"},
	} {
		t.Run(name, func(t *testing.T) {
			r := contractVersion(c.code, c.content)
			if r.OK != c.ok || !strings.Contains(r.Detail, c.want) || r.Rule != "contract" {
				t.Fatalf("%+v, want ok=%v and %q", r, c.ok, c.want)
			}
		})
	}
}

func TestParseProbes(t *testing.T) {
	rs, err := parseProbes("PASS\tuser\tuid 10001, gid 10001\nFAIL\ttrust: curl\tdoesn't trust the mounted CA: curl: (60) x\n")
	if err != nil || len(rs) != 2 || !rs[0].OK || rs[1].OK || rs[1].Rule != "trust: curl" || !strings.HasPrefix(rs[1].Detail, "doesn't") {
		t.Fatalf("%+v, %v", rs, err)
	}
	// Anything else is refused: the probes' output is all check reports, so a stray line must not pass unseen.
	for _, bad := range []string{"", "PASS\tuser\n", "OK\tuser\tx\n", "PASS\t\tx\n", "PASS\tuser\tx\nsomething else\n"} {
		if _, err := parseProbes(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestProfileImage(t *testing.T) {
	c := mustConfig(t, testConfig+`  other:
    image: example.org/other:2
    hosts: [github.com]
`)
	s := spec()
	set, err := StatefulSet(c, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Spec.Template.Spec.Containers[0].Image; got != "example.org/agent:1" {
		t.Errorf("the default profile runs %s, want the default image", got)
	}
	s.Profile = "other"
	if set, err = StatefulSet(c, s); err != nil {
		t.Fatal(err)
	}
	if got := set.Spec.Template.Spec.Containers[0].Image; got != "example.org/other:2" {
		t.Errorf("profile other runs %s, want its own image", got)
	}
}

// Angband knows no harness (phase 7, decision 2): a harness's settings come with its image, not from the pod.
func TestNoHarnessSettings(t *testing.T) {
	set, err := StatefulSet(mustConfig(t, testConfig), spec())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range set.Spec.Template.Spec.Containers[0].Env {
		if strings.HasPrefix(e.Name, "CLAUDE_") || e.Name == "DISABLE_AUTOUPDATER" || e.Name == "USE_BUILTIN_RIPGREP" {
			t.Errorf("the pod sets %s, a harness's setting", e.Name)
		}
	}
}
