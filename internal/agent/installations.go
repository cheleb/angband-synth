package agent

import (
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// Installations say how a grant names a repository (plans/several-organizations.md, step 14b): owner/repo when an
// installation names its owner, the short name otherwise. They are the owners the catalog's github-app secrets name
// (their source's owner) and those of the GitHubInstallation objects, whatever their status: angband-authz decides
// whether one is accepted, and a full name it doesn't accept is refused (UnknownInstallation), where a short one
// would mean the catalog's installation, another organization's repository of that name.
type Installations struct {
	Catalog []string // the catalog's owners, lower-cased
	Objects []string // the GitHubInstallation objects' owners, lower-cased
}

// Known says whether an installation names the owner (GitHub logins ignore case).
func (in *Installations) Known(owner string) bool {
	if in == nil {
		return false
	}
	o := strings.ToLower(owner)
	return slices.Contains(in.Catalog, o) || slices.Contains(in.Objects, o)
}

// ScopeName is how a grant's scope names owner/repo: the full name when an installation names the owner, or when the
// catalog names its own (a short name would then mean the catalog's, another organization); the short name otherwise,
// on a catalog that names no owner (today's: nothing changes). A nil Installations is the short name, as before 14b.
func (in *Installations) ScopeName(owner, repo string) string {
	if in == nil || (len(in.Catalog) == 0 && !in.Known(owner)) {
		return repo
	}
	return owner + "/" + repo
}

// NotInstalled says why a repository can't be reached: no installation names its owner, and a short name would mean
// the catalog's. Nil when one does, or when the catalog names no owner (the short name is the catalog's installation).
func (in *Installations) NotInstalled(owner string) error {
	if in == nil || len(in.Catalog) == 0 || in.Known(owner) {
		return nil
	}
	return refuse(Invalid, "Angband isn't installed on %s", owner)
}

// CatalogOwners are the owners the catalog's github-app secrets name (grants.yaml), lower-cased and sorted.
func CatalogOwners(grantsYAML string) ([]string, error) {
	var c struct {
		Secrets map[string]struct {
			Source struct {
				Type  string `json:"type"`
				Owner string `json:"owner"`
			} `json:"source"`
		} `json:"secrets"`
	}
	if err := yaml.Unmarshal([]byte(grantsYAML), &c); err != nil {
		return nil, fmt.Errorf("the catalog: %w", err)
	}
	var out []string
	for _, s := range c.Secrets {
		if o := strings.ToLower(s.Source.Owner); s.Source.Type == "github-app" && o != "" && !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	slices.Sort(out)
	return out, nil
}

// ObjectOwners are the GitHubInstallation objects' owners (their names: the owner, lower-cased), sorted.
func ObjectOwners(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if o := strings.ToLower(n); !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	slices.Sort(out)
	return out
}
