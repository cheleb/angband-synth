package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The shipped catalog (rendered without local IDs) parses with the real parser, and every shipped AgentGrant
// is accepted against it (known secrets, scopes within their ceilings).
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
	// With no files and no sources, every secret is unavailable, but known: enough to check the grants.
	p, err := ParseGrants([]byte(strings.Join(body, "\n")), func(string) (string, error) { return "", os.ErrNotExist }, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	for _, sec := range p.Secrets {
		if strings.HasPrefix(sec.Name, "GITHUB_APP_") && sec.Unavailable == "" {
			t.Errorf("%s should be unavailable here: %+v", sec.Name, sec)
		}
	}
	// github-app secrets aren't built without a factory, so mark them scopable from the catalog's ceilings.
	for _, sec := range p.Secrets {
		if strings.HasPrefix(sec.Name, "GITHUB_APP_") {
			sec.Scopable, sec.Ceiling = true, []string{"angband-spike", "angband-spike-other"}
		}
	}

	raw, err := os.ReadFile("../manifests/44-agentgrants.yaml")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, doc := range strings.Split(string(raw), "\n---") {
		var obj struct {
			Kind     string         `json:"kind"`
			Metadata map[string]any `json:"metadata"`
			Spec     map[string]any `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			t.Fatal(err)
		}
		if obj.Kind != "AgentGrant" {
			continue
		}
		b, _ := json.Marshal(obj.Spec)
		var spec AgentGrantSpec
		if err := json.Unmarshal(b, &spec); err != nil {
			t.Fatal(err)
		}
		g := &AgentGrant{Name: obj.Metadata["name"].(string), Spec: spec}
		if ok, reason, msg := CheckGrant(p, g); !ok {
			t.Errorf("shipped grant %s not accepted: %s %s", g.Name, reason, msg)
		}
		n++
	}
	if n < 5 {
		t.Errorf("only %d AgentGrants in 44-agentgrants.yaml", n)
	}
}
