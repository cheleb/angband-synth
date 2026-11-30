package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The real grants manifest (rendered without local IDs) parses, and its GitHub App secrets are unavailable until configured.
func TestShippedGrantsParse(t *testing.T) {
	out, err := exec.Command("../scripts/render-grants.sh").Output()
	if err != nil {
		t.Skip("render-grants.sh:", err)
	}
	s := string(out)
	i := strings.Index(s, "grants.yaml: |\n")
	var body []string
	for _, l := range strings.Split(s[i+len("grants.yaml: |\n"):], "\n") {
		body = append(body, strings.TrimPrefix(l, "    "))
	}
	p, err := ParseGrants([]byte(strings.Join(body, "\n")), func(string) (string, error) { return "", os.ErrNotExist }, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"spike-5", "spike-6"} {
		if _, ok := p.Runs[r]; !ok {
			t.Errorf("run %s missing", r)
		}
	}
	for _, sec := range p.Secrets {
		if strings.HasPrefix(sec.Name, "GITHUB_APP_") && sec.Unavailable == "" {
			t.Errorf("%s should be unavailable here: %+v", sec.Name, sec)
		}
	}
}
