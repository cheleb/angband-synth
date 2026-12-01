package authz

import (
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// fixture keeps the tests' compact format (a secret catalog plus "runs:") and turns the runs into AgentGrants.
type fixture struct {
	p      *Policy
	grants map[string]*AgentGrant
}

func parseFixture(data string, readValue func(string) (string, error), src Sources) (*fixture, error) {
	var raw struct {
		Secrets map[string]any            `json:"secrets"`
		Runs    map[string]AgentGrantSpec `json:"runs"`
	}
	if err := yaml.Unmarshal([]byte(data), &raw); err != nil {
		return nil, err
	}
	catalog, _ := yaml.Marshal(map[string]any{"secrets": raw.Secrets})
	p, err := ParseGrants(catalog, readValue, src)
	if err != nil {
		return nil, err
	}
	f := &fixture{p: p, grants: map[string]*AgentGrant{}}
	for name, spec := range raw.Runs {
		f.grants[name] = &AgentGrant{Namespace: "angband-spike", Name: name, Generation: 1, Spec: spec}
	}
	return f, nil
}

func mustFixture(t *testing.T, data string, readValue func(string) (string, error), src Sources) *fixture {
	t.Helper()
	f, err := parseFixture(data, readValue, src)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// auth authorizes a request from agent (its grant looked up by name; "" = unknown caller).
func (f *fixture) auth(agent, host string, headers map[string]string) Decision {
	return Authorize(f.p, f.grants[agent], time.Now(), agent, host, headers)
}
