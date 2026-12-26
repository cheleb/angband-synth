package agent

import (
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Installations say how a grant names a repository (plans/several-organizations.md, step 14b): owner/repo when an
// installation names its owner, the short name otherwise. They are the owners the catalog's github-app secrets name
// (their source's owner) and those of the GitHubInstallation objects, whatever their status: angband-authz decides
// whether one is accepted, and a full name it doesn't accept is refused (UnknownInstallation), where a short one
// would mean the catalog's installation, another organization's repository of that name.
//
// Since step 17 (plans/catalog-free-organizations.md) the catalog normally has no installation of its own (Template):
// Catalog is empty, every organization is an object, every name is full (decision 5), and an owner no object names
// is not installed. A catalog with one (named or not) still reads as before, for one release: the rollback.
type Installations struct {
	Catalog []string // the catalog's owners, lower-cased
	// Template: a github-app secret of the catalog has no installation of its own (decision 1). LinkedOnly: an
	// anthropic-wif secret has no Anthropic organization of its own, so the catalog's installation has none either.
	Template, LinkedOnly bool
	Objects              []string // the GitHubInstallation objects' owners, lower-cased
	// Refused are the objects angband-authz hasn't accepted (step 14c), by owner: why, as their status says it.
	Refused map[string]string
	// Links are the objects' Anthropic organizations, by owner ("": none), and Anthropic the accepted
	// AnthropicOrganizations' names: where the organization's Claude access comes from
	// (plans/anthropic-organizations.md, decision 8).
	Links     map[string]string
	Anthropic []string
}

// NoAnthropic says why a repository's owner has no Anthropic organization, as angband-authz decides it (decision 4):
// "" for one whose object links an accepted one; on a catalog with an Anthropic organization of its own (not
// LinkedOnly), "" too for the catalog's own installation, and for any owner when the catalog has an installation that
// names no owner and no object names it (one organization, as before). A nil Installations says "" (no catalog to read).
func (in *Installations) NoAnthropic(owner string) string {
	o := strings.ToLower(owner)
	switch link, linked := in.linkOf(o); {
	case in == nil:
		return ""
	case !in.LinkedOnly && slices.Contains(in.Catalog, o):
		return ""
	case slices.Contains(in.Objects, o) && !linked:
		return fmt.Sprintf("%s is linked to no Anthropic organization", owner)
	case slices.Contains(in.Objects, o) && !slices.Contains(in.Anthropic, link):
		return fmt.Sprintf("%s is linked to the Anthropic organization %s, which isn't ready", owner, link)
	case slices.Contains(in.Objects, o), !in.LinkedOnly && in.shortNames():
		return ""
	case slices.Contains(in.Catalog, o):
		return fmt.Sprintf("%s is the catalog's own installation, and the catalog has no Anthropic organization of its own: "+
			"an operator makes %s a GitHubInstallation, linked to one", owner, owner)
	default:
		return fmt.Sprintf("Angband isn't installed on %s", owner)
	}
}

// shortNames is whether a short name means the catalog's installation: the catalog has one, and it names no owner
// (before step 14).
func (in *Installations) shortNames() bool {
	return len(in.Catalog) == 0 && !in.Template
}

// AnyOwner is whether an owner no installation names may do: there's no catalog to read, or its own installation names
// no owner.
func (in *Installations) AnyOwner() bool {
	return in == nil || in.shortNames()
}

func (in *Installations) linkOf(owner string) (string, bool) {
	if in == nil {
		return "", false
	}
	l := in.Links[owner]
	return l, l != ""
}

// AddAnthropic records the accepted AnthropicOrganizations (Accepted True for their current generation).
func (in *Installations) AddAnthropic(objs []v1alpha1.AnthropicOrganization) {
	for _, o := range objs {
		if c := meta.FindStatusCondition(o.Status.Conditions, "Accepted"); c != nil && c.ObservedGeneration == o.Generation && c.Status == metav1.ConditionTrue {
			in.Anthropic = append(in.Anthropic, o.Name)
		}
	}
	slices.Sort(in.Anthropic)
}

// Known says whether an installation names the owner (GitHub logins ignore case).
func (in *Installations) Known(owner string) bool {
	if in == nil {
		return false
	}
	o := strings.ToLower(owner)
	return slices.Contains(in.Catalog, o) || slices.Contains(in.Objects, o)
}

// ScopeName is how a grant's scope names owner/repo: always the full name (step 17, decision 5), but for an owner no
// installation names on a catalog whose own installation names no owner (before step 14: the short name is the
// catalog's). A nil Installations is the short name, as before 14b.
func (in *Installations) ScopeName(owner, repo string) string {
	if in == nil || (in.shortNames() && !in.Known(owner)) {
		return repo
	}
	return owner + "/" + repo
}

// NotInstalled says why a repository can't be reached (decision 8): its owner's GitHubInstallation isn't accepted, or
// no installation names its owner. Nil when an accepted one does, or, on a catalog whose own installation names no
// owner, when no object names this one (the short name is the catalog's installation).
func (in *Installations) NotInstalled(owner string) error {
	if in == nil {
		return nil
	}
	if why, ok := in.Refused[strings.ToLower(owner)]; ok {
		return refuse(NotInstalled, "Angband's installation on %s isn't accepted (%s): an admin checks its GitHubInstallation", owner, why)
	}
	if in.shortNames() || in.Known(owner) {
		return nil
	}
	return refuse(NotInstalled, "Angband isn't installed on %s", owner)
}

// Via is the owner whose own placeholder reaches the owner's installation, for a grant that spans every installation
// (installation: true, unscoped; step 14c): an accepted GitHubInstallation's. "" for the plain placeholder: the
// catalog's installation (none on a Template catalog: NotInstalled refuses such an owner first).
func (in *Installations) Via(owner string) string {
	o := strings.ToLower(owner)
	if in == nil || !slices.Contains(in.Objects, o) || slices.Contains(in.Catalog, o) {
		return ""
	}
	if _, refused := in.Refused[o]; refused {
		return ""
	}
	return owner
}

// OwnerPlaceholder is a github-app secret's placeholder for one owner's installation (plans/several-organizations.md,
// decision 7): ANGBAND_PH_<NAME>__<OWNER>, the owner upper-cased, - as _. It must stay angband-authz's
// (authz.OwnerPlaceholder; a test holds them together).
func OwnerPlaceholder(placeholder, owner string) string {
	if owner == "" {
		return placeholder
	}
	return placeholder + "__" + strings.ToUpper(strings.ReplaceAll(owner, "-", "_"))
}

// ReadCatalog is what the catalog's secrets (grants.yaml) say about installations: the owners its github-app secrets
// name, lower-cased and sorted; whether one has no installation of its own (Template); whether an anthropic-wif
// secret has no Anthropic organization of its own (LinkedOnly). As angband-authz reads them (internal/authz/policy.go).
func ReadCatalog(grantsYAML string) (*Installations, error) {
	var c struct {
		Secrets map[string]struct {
			Source struct {
				Type           string `json:"type"`
				Owner          string `json:"owner"`
				ClientID       string `json:"clientId"`
				InstallationID string `json:"installationId"`
				PrivateKey     string `json:"privateKey"`
				Signer         any    `json:"signer"`
				// anthropic-wif
				FederationRuleID string `json:"federationRuleId"`
				OrganizationID   string `json:"organizationId"`
				WorkspaceID      string `json:"workspaceId"`
				ServiceAccountID string `json:"serviceAccountId"`
			} `json:"source"`
		} `json:"secrets"`
	}
	if err := yaml.Unmarshal([]byte(grantsYAML), &c); err != nil {
		return nil, fmt.Errorf("the catalog: %w", err)
	}
	in := &Installations{}
	for _, s := range c.Secrets {
		src := s.Source
		switch o := strings.ToLower(src.Owner); {
		case src.Type == "github-app" && o == "" && src.ClientID == "" && src.InstallationID == "" && src.PrivateKey == "" && src.Signer == nil:
			in.Template = true
		case src.Type == "github-app" && o != "" && !slices.Contains(in.Catalog, o):
			in.Catalog = append(in.Catalog, o)
		case src.Type == "anthropic-wif" && src.FederationRuleID == "" && src.OrganizationID == "" && src.WorkspaceID == "" && src.ServiceAccountID == "":
			in.LinkedOnly = true
		}
	}
	slices.Sort(in.Catalog)
	return in, nil
}

// AddObjects records the GitHubInstallation objects: their owners (their names: the owner, lower-cased), and those
// angband-authz hasn't accepted (Accepted True for their current generation), with why.
func (in *Installations) AddObjects(objs []v1alpha1.GitHubInstallation) {
	for _, o := range objs {
		owner := strings.ToLower(o.Name)
		if !slices.Contains(in.Objects, owner) {
			in.Objects = append(in.Objects, owner)
		}
		if in.Links == nil {
			in.Links = map[string]string{}
		}
		in.Links[owner] = o.Spec.Anthropic
		c := meta.FindStatusCondition(o.Status.Conditions, "Accepted")
		switch {
		case c == nil || c.ObservedGeneration != o.Generation:
			in.refuse(owner, "not checked yet")
		case c.Status != metav1.ConditionTrue:
			in.refuse(owner, c.Reason+": "+c.Message)
		}
	}
	slices.Sort(in.Objects)
}

func (in *Installations) refuse(owner, why string) {
	if in.Refused == nil {
		in.Refused = map[string]string{}
	}
	in.Refused[owner] = why
}
