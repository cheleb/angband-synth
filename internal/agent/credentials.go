package agent

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Credentials (format version 4, plans/phase-7g-users.md decisions 6–7): what an agent acts as with a provider, chosen
// apart from its profile. A profile says what an agent may touch and which tools it runs; for each provider here
// (anthropic, and later others), exactly one choice is added: its secret, its environment, its hosts. Angband knows no
// provider by name: they're the cluster's, in the ConfigMap.
type Credentials map[string]Provider

// Provider is one provider's choices, and the one used when none is asked for.
type Provider struct {
	Default string                `json:"default"`
	Choices map[string]Credential `json:"choices"`
}

// Credential is what one choice adds to an agent's grant and environment.
type Credential struct {
	Secret string            `json:"secret"`
	Env    map[string]string `json:"env"` // variable → placeholder
	Hosts  []string          `json:"hosts"`
}

func (cs Credentials) check() error {
	for _, p := range slices.Sorted(maps.Keys(cs)) {
		pr := cs[p]
		if len(pr.Choices) == 0 {
			return fmt.Errorf("credentials.%s: no choices", p)
		}
		if _, ok := pr.Choices[pr.Default]; !ok {
			return fmt.Errorf("credentials.%s: default %q is not one of its choices (%s)", p, pr.Default, strings.Join(slices.Sorted(maps.Keys(pr.Choices)), ", "))
		}
		for _, n := range slices.Sorted(maps.Keys(pr.Choices)) {
			c := pr.Choices[n]
			if c.Secret == "" || len(c.Env) == 0 || len(c.Hosts) == 0 {
				return fmt.Errorf("credentials.%s.%s: a secret, an environment and hosts are required", p, n)
			}
			for k, v := range c.Env {
				if !envName.MatchString(k) || !strings.HasPrefix(v, PlaceholderPrefix) || !envName.MatchString(v) {
					return fmt.Errorf("credentials.%s.%s: env %s: %q is not a placeholder (%s…)", p, n, k, v, PlaceholderPrefix)
				}
			}
		}
	}
	return nil
}

// owns says whether a secret, variable or host belongs to one of the credentials: a profile may not name it.
func (cs Credentials) owns() (secrets, env map[string]string) {
	secrets, env = map[string]string{}, map[string]string{}
	for p, pr := range cs {
		for _, c := range pr.Choices {
			secrets[c.Secret] = p
			for k := range c.Env {
				env[k] = p
			}
		}
	}
	return secrets, env
}

// checkProfile refuses a profile naming a credential's secret or variable: the credential is chosen apart.
func (cs Credentials) checkProfile(p Profile) error {
	secrets, env := cs.owns()
	for _, s := range p.Secrets {
		if prov, ok := secrets[s]; ok {
			return fmt.Errorf("secret %s is a %s credential: choose it with --credential %s=<choice>, not in a profile", s, prov, prov)
		}
	}
	for k := range p.Env {
		if prov, ok := env[k]; ok {
			return fmt.Errorf("env %s belongs to a %s credential: choose it with --credential %s=<choice>, not in a profile", k, prov, prov)
		}
	}
	return nil
}

// with is the profile plus one credential per provider: the choice asked for, else the provider's default.
func (cs Credentials) with(p Profile, asked map[string]string) (Profile, error) {
	for prov := range asked {
		if _, ok := cs[prov]; !ok {
			if len(cs) == 0 {
				return Profile{}, fmt.Errorf("credential %s: this cluster's %s has no credentials (format 4): upgrade the chart", prov, ConfigMapName)
			}
			return Profile{}, fmt.Errorf("credential %s: no such provider (the cluster has %s)", prov, strings.Join(slices.Sorted(maps.Keys(cs)), ", "))
		}
	}
	out := p
	out.Secrets = slices.Clone(p.Secrets)
	out.Hosts = slices.Clone(p.Hosts)
	out.Env = maps.Clone(p.Env)
	if out.Env == nil {
		out.Env = map[string]string{}
	}
	for _, prov := range slices.Sorted(maps.Keys(cs)) {
		pr := cs[prov]
		choice := asked[prov]
		if choice == "" {
			choice = pr.Default
		}
		c, ok := pr.Choices[choice]
		if !ok {
			return Profile{}, fmt.Errorf("credential %s=%s: no such choice (the cluster has %s)", prov, choice, strings.Join(slices.Sorted(maps.Keys(pr.Choices)), ", "))
		}
		if !slices.Contains(out.Secrets, c.Secret) {
			out.Secrets = append(out.Secrets, c.Secret)
		}
		for _, h := range c.Hosts {
			if !slices.Contains(out.Hosts, h) {
				out.Hosts = append(out.Hosts, h)
			}
		}
		maps.Copy(out.Env, c.Env)
	}
	return out, nil
}

// ParseCredentialFlags reads provider=choice pairs (--credential, repeatable).
func ParseCredentialFlags(pairs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range pairs {
		p, c, ok := strings.Cut(kv, "=")
		if !ok || p == "" || c == "" {
			return nil, fmt.Errorf("--credential %q: want provider=choice, such as anthropic=personal", kv)
		}
		if _, dup := out[p]; dup {
			return nil, fmt.Errorf("--credential %s given twice", p)
		}
		out[p] = c
	}
	return out, nil
}
