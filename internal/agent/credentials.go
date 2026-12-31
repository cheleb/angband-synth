package agent

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Credentials (format version 4, plans/phase-7g-users.md decisions 6–7): what an agent acts as with a provider, chosen
// apart from its profile. A profile says what an agent may touch and which tools it runs; for each provider here
// (anthropic, and later others), exactly one choice is added: its secret, its environment, its hosts. From format version 6, only for the providers of the
// profile's harness (harness.go). Angband knows no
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
	// ByGrant marks the organization's access (plans/several-organizations.md, step 15): only for a user an admin
	// granted it on the repository's organization (User spec.federated), for agents or for runs.
	ByGrant bool `json:"byGrant,omitempty"`
}

// Chosen is each provider's choice as an agent or a run gets it: the one asked for, else the provider's default.
func (cs Credentials) Chosen(asked map[string]string) map[string]string {
	out := map[string]string{}
	for prov, pr := range cs {
		out[prov] = cmp.Or(asked[prov], pr.Default)
	}
	return out
}

// ByGrantSecrets are the secrets of the choices marked byGrant: the organization's access.
func (cs Credentials) ByGrantSecrets() []string {
	var out []string
	for _, pr := range cs {
		for _, c := range pr.Choices {
			if c.ByGrant && !slices.Contains(out, c.Secret) {
				out = append(out, c.Secret)
			}
		}
	}
	slices.Sort(out)
	return out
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

// reaches is a provider with a choice that uses this host, if there is one.
func (cs Credentials) reaches(host string) (string, bool) {
	for _, prov := range slices.Sorted(maps.Keys(cs)) {
		for _, c := range cs[prov].Choices {
			if slices.Contains(c.Hosts, host) {
				return prov, true
			}
		}
	}
	return "", false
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
			return Profile{}, refuse(Invalid, "credential %s: no such provider (the cluster has %s)", prov, strings.Join(slices.Sorted(maps.Keys(cs)), ", "))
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
			return Profile{}, refuse(Invalid, "credential %s=%s: no such choice (the cluster has %s)", prov, choice, strings.Join(slices.Sorted(maps.Keys(pr.Choices)), ", "))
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

// UserConfigMapName is a user's own preferences, in their namespace (plans/phase-7g-users.md, decision 15): theirs to
// write (the chart's Role angband-user), read by the CLI. A key naming a provider is its default choice for this user,
// such as `anthropic: personal`; other keys are left for later preferences.
const UserConfigMapName = "angband-user"

// UserCredentials reads the preferences in namespace: provider → choice, for the cluster's providers only. No
// ConfigMap, or one the caller may not read (the shared namespace): none, and no error.
func UserCredentials(ctx context.Context, kc kubernetes.Interface, namespace string, cs Credentials) (map[string]string, error) {
	cm, err := kc.CoreV1().ConfigMaps(namespace).Get(ctx, UserConfigMapName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("your preferences (ConfigMap %s/%s): %w", namespace, UserConfigMapName, err)
	}
	out := map[string]string{}
	for prov, pr := range cs {
		choice := strings.TrimSpace(cm.Data[prov])
		if choice == "" {
			continue
		}
		if _, ok := pr.Choices[choice]; !ok {
			return nil, fmt.Errorf("your preferences (ConfigMap %s/%s): %s: %q is not one of the cluster's choices (%s)", namespace,
				UserConfigMapName, prov, choice, strings.Join(slices.Sorted(maps.Keys(pr.Choices)), ", "))
		}
		out[prov] = choice
	}
	return out, nil
}

// SetUserCredentials replaces the preferences in namespace with prefs (provider → choice), each checked against the
// cluster's choices: a provider left out goes back to the cluster's default. The ConfigMap's other keys stay. It
// returns the preferences as stored.
func SetUserCredentials(ctx context.Context, kc kubernetes.Interface, namespace string, cs Credentials, prefs map[string]string) (map[string]string, error) {
	for prov, choice := range prefs {
		pr, ok := cs[prov]
		if !ok {
			return nil, refuse(Invalid, "credential %s: no such provider (the cluster has %s)", prov, strings.Join(slices.Sorted(maps.Keys(cs)), ", "))
		}
		if _, ok := pr.Choices[choice]; !ok {
			return nil, refuse(Invalid, "credential %s=%s: no such choice (the cluster has %s)", prov, choice, strings.Join(slices.Sorted(maps.Keys(pr.Choices)), ", "))
		}
	}
	cms := kc.CoreV1().ConfigMaps(namespace)
	cm, err := cms.Get(ctx, UserConfigMapName, metav1.GetOptions{})
	create := apierrors.IsNotFound(err)
	switch {
	case create:
		cm = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: UserConfigMapName, Namespace: namespace}}
	case err != nil:
		return nil, err
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	for prov := range cs {
		delete(cm.Data, prov)
	}
	maps.Copy(cm.Data, prefs)
	if create {
		_, err = cms.Create(ctx, cm, metav1.CreateOptions{})
	} else {
		_, err = cms.Update(ctx, cm, metav1.UpdateOptions{})
	}
	if err != nil {
		return nil, err
	}
	return maps.Clone(prefs), nil
}

// UserNamespacePrefix starts a user's namespace: angband-u-<id> (plans/phase-7g-users.md, decision 2; the chart's
// angband.users).
const UserNamespacePrefix = "angband-u-"

// UserNamespace is a user's namespace.
func UserNamespace(id string) string { return UserNamespacePrefix + id }
