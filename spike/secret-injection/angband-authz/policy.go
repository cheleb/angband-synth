package main

import (
	"fmt"
	"sort"

	"sigs.k8s.io/yaml"
)

// GrantsFile is the content of the angband-grants ConfigMap (key grants.yaml).
type GrantsFile struct {
	Secrets map[string]SecretSpec `json:"secrets"`
	Runs    map[string]RunGrant   `json:"runs"`
}

// SecretSpec describes a secret without its value. Values come from files named after the secret.
type SecretSpec struct {
	Placeholder string   `json:"placeholder"`
	Hosts       []string `json:"hosts"`
	Surfaces    []string `json:"surfaces"`
}

// RunGrant is what one run may do: which secrets it may use, and which hosts it may reach at all.
type RunGrant struct {
	Secrets []string `json:"secrets"`
	Hosts   []string `json:"hosts"`
}

// Policy is an immutable snapshot: the secrets (with values) and the per-run grants.
type Policy struct {
	Secrets []*Secret
	Runs    map[string]RunGrant
}

// ParseGrants builds a Policy. readValue returns the real value of a secret by name.
// Errors are returned rather than partially applied: the caller keeps the previous policy.
func ParseGrants(data []byte, readValue func(name string) (string, error)) (*Policy, error) {
	var f GrantsFile
	if err := yaml.UnmarshalStrict(data, &f); err != nil {
		return nil, fmt.Errorf("parse grants: %w", err)
	}
	p := &Policy{Runs: f.Runs}
	if p.Runs == nil {
		p.Runs = map[string]RunGrant{}
	}
	names := make([]string, 0, len(f.Secrets))
	for n := range f.Secrets {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		spec := f.Secrets[n]
		if spec.Placeholder == "" || len(spec.Hosts) == 0 || len(spec.Surfaces) == 0 {
			return nil, fmt.Errorf("secret %s: placeholder, hosts and surfaces are required", n)
		}
		if !anyPlaceholder.MatchString(spec.Placeholder) {
			return nil, fmt.Errorf("secret %s: placeholder must contain ANGBAND_PH_", n)
		}
		v, err := readValue(n)
		if err != nil {
			return nil, fmt.Errorf("secret %s: value: %w", n, err)
		}
		p.Secrets = append(p.Secrets, &Secret{Name: n, Placeholder: spec.Placeholder, Value: NormalizeValue(v), Hosts: spec.Hosts, Surfaces: spec.Surfaces})
	}
	for run, g := range p.Runs {
		for _, s := range g.Secrets {
			if _, ok := f.Secrets[s]; !ok {
				return nil, fmt.Errorf("run %s: unknown secret %s", run, s)
			}
		}
	}
	return p, nil
}

// Authorize decides one request (option B: deny unless a known, granted run calls a host on its list).
// run is "" when the caller is not a known pod with a run label.
func Authorize(p *Policy, run, host string, headers map[string]string) Decision {
	if p == nil {
		return deny(false, "no policy loaded")
	}
	if run == "" {
		return deny(false, "unknown caller")
	}
	g, ok := p.Runs[run]
	if !ok {
		return deny(false, "no grant for run %s", run)
	}
	if !hostAllowed(host, g.Hosts) {
		return deny(false, "host %s not allowed for run %s", host, run)
	}
	granted := map[string]bool{}
	for _, s := range g.Secrets {
		granted[s] = true
	}
	return Decide(headers, host, p.Secrets, granted)
}
