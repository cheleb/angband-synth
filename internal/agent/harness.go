package agent

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// DefaultHarness is a profile's harness when it names none, and the one the cluster's default image runs.
const DefaultHarness = "claude"

// Harness (format version 6, plans/profile-harness.md) is a coding agent the cluster's profiles may run: an agent gets
// one credential for each provider named here, and none of another harness's. Angband knows no harness by name but the
// default: they're the cluster's, in the ConfigMap.
type Harness struct {
	// Image is the image of a profile that names none. Without it, only the default harness has one: the cluster's.
	Image string `json:"image,omitempty"`
	// Credentials are the providers it uses, by their name in Config.Credentials.
	Credentials []string `json:"credentials"`
}

// checkHarnesses checks the ConfigMap's harnesses: there from format version 6, with the default one, each on providers
// the cluster has.
func (c *Config) checkHarnesses() error {
	if c.Version < 6 {
		if len(c.Harnesses) > 0 {
			return fmt.Errorf("harnesses needs format version 6, this ConfigMap is version %d", c.Version)
		}
		return nil
	}
	if _, ok := c.Harnesses[DefaultHarness]; !ok {
		return fmt.Errorf("harnesses: %s, the default one, is missing", DefaultHarness)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Harnesses)) {
		for _, prov := range c.Harnesses[name].Credentials {
			if _, ok := c.Credentials[prov]; !ok {
				return fmt.Errorf("harnesses.%s: %q is not one of the credentials (%s)", name, prov, names(c.Credentials))
			}
		}
	}
	return nil
}

// harness is a profile's harness, its name and what the cluster says of it. Before format version 6 there is only the
// default one, which uses every provider.
func (c *Config) harness(p Profile) (string, Harness, error) {
	name := cmp.Or(p.Harness, DefaultHarness)
	if c.Version < 6 {
		if name != DefaultHarness {
			return name, Harness{}, refuse(Invalid, "harness %s: this cluster's %s has no harnesses (format 6): upgrade the chart", name, ConfigMapName)
		}
		return name, Harness{Credentials: slices.Sorted(maps.Keys(c.Credentials))}, nil
	}
	h, ok := c.Harnesses[name]
	if !ok {
		return name, Harness{}, refuse(Invalid, "no harness %q (the cluster has %s)", name, names(c.Harnesses))
	}
	return name, h, nil
}

// HarnessNames are the harnesses a profile may name, sorted.
func (c *Config) HarnessNames() []string {
	if c.Version < 6 {
		return []string{DefaultHarness}
	}
	return slices.Sorted(maps.Keys(c.Harnesses))
}

// CredentialsOf are the credentials an agent with this profile may be given: its harness's providers, and no other's.
func (c *Config) CredentialsOf(p Profile) (Credentials, error) {
	_, h, err := c.harness(p)
	if err != nil {
		return nil, err
	}
	out := Credentials{}
	for _, prov := range h.Credentials {
		out[prov] = c.Credentials[prov]
	}
	return out, nil
}

// checkHosts refuses a profile a host that only another harness's credentials use: its agents have none for it.
func (c *Config) checkHosts(p Profile) error {
	name, _, err := c.harness(p)
	if err != nil {
		return err
	}
	own, err := c.CredentialsOf(p)
	if err != nil {
		return err
	}
	for _, h := range p.Hosts {
		if prov, ok := c.Credentials.reaches(h); ok {
			if _, mine := own.reaches(h); !mine {
				return refuse(Invalid, "host %s is for %s credentials, which the harness %s doesn't use", h, prov, name)
			}
		}
	}
	return nil
}

// ImageOf is the image an agent with this profile runs: the profile's, else its harness's, else the cluster's, which
// is the default harness's.
func (c *Config) ImageOf(p Profile) (string, error) {
	name, h, err := c.harness(p)
	switch {
	case err != nil:
		return "", err
	case p.Image != "" || h.Image != "":
		return cmp.Or(p.Image, h.Image), nil
	case name != DefaultHarness:
		return "", refuse(Invalid, "harness %s has no image: the profile names one (the cluster's default image runs %s)", name, DefaultHarness)
	}
	return c.Image, nil
}

// resolve is a profile as an agent gets it: its image, and one credential for each of its harness's providers, the
// choice asked for or the provider's default.
func (c *Config) resolve(p Profile, asked map[string]string) (Profile, error) {
	creds, err := c.CredentialsOf(p)
	if err != nil {
		return Profile{}, err
	}
	for _, prov := range slices.Sorted(maps.Keys(asked)) {
		_, known := c.Credentials[prov]
		if !known && len(c.Credentials) > 0 {
			return Profile{}, refuse(Invalid, "credential %s: no such provider (the cluster has %s)", prov, names(c.Credentials))
		}
		if _, ok := creds[prov]; known && !ok {
			return Profile{}, refuse(Invalid, "credential %s: the profile's harness, %s, doesn't use it (it uses %s)", prov,
				cmp.Or(p.Harness, DefaultHarness), cmp.Or(names(creds), "none"))
		}
	}
	image, err := c.ImageOf(p)
	if err != nil {
		return Profile{}, err
	}
	out, err := creds.with(p, asked)
	out.Image = image
	return out, err
}

func names[V any](m map[string]V) string { return strings.Join(slices.Sorted(maps.Keys(m)), ", ") }
