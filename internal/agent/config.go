// Package agent defines a long-lived agent for one repository: its AgentGrant and its StatefulSet (a pod with a
// workspace volume). The CLI (cmd/angband) and the end-to-end tests both build agents with it, so what the tests
// prove is what users deploy.
//
// The defaults come from the cluster: the chart publishes them in the ConfigMap angband-agents of each agents'
// namespace (deploy/charts/angband/templates/agents.yaml). An agent only ever holds placeholders: this package
// never reads a Secret, and refuses any environment value that isn't one.
package agent

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"sigs.k8s.io/yaml"
)

const (
	// ConfigMapName is the chart's ConfigMap with the agents' defaults, ConfigKey its key.
	ConfigMapName = "angband-agents"
	ConfigKey     = "config.yaml"
	// ConfigVersion is the format the chart writes; the ConfigMap says which one it holds. This package reads it and
	// every older one (MinConfigVersion): version 2 added a profile's workspace size, version 3 the runs' defaults,
	// version 4 the credentials (credentials.go), version 5 none of the profiles: they're Profile objects (LoadConfig),
	// version 6 the harnesses (harness.go), version 7 the rule on images (images.go), which the chart writes only when it's on.
	ConfigVersion    = 7
	MinConfigVersion = 1
	// PlaceholderPrefix starts every value an agent may hold for a secret.
	PlaceholderPrefix = "ANGBAND_PH_"
)

// Config is the content of the ConfigMap angband-agents.
type Config struct {
	Version         int    `json:"version"`
	Image           string `json:"image"`
	ImagePullPolicy string `json:"imagePullPolicy"`
	// CABundle is the ConfigMap (key ca.crt) with the CA agents trust: the gateway's.
	CABundle string `json:"caBundle"`
	// Gateway is the Service agents reach; its ClusterIP goes in their hostAliases, for Hosts.
	Gateway Ref      `json:"gateway"`
	Hosts   []string `json:"hosts"`
	// Authz is where angband-authz runs and how its pods are labelled (angband logs).
	Authz Selector `json:"authz"`
	// Forge is the base URL repositories are cloned from: <forge>/<owner>/<repo>.
	Forge     string      `json:"forge"`
	Git       GitIdentity `json:"git"`
	Workspace Workspace   `json:"workspace"`
	// Profiles are the ConfigMap's up to format version 4; from 5, LoadConfig fills them from the Profile objects.
	Profiles map[string]Profile `json:"profiles,omitempty"`
	// Runs are the defaults of runs (format version 3); without them, DefaultRunDeadline and DefaultRunTTL.
	Runs *RunDefaults `json:"runs,omitempty"`
	// Credentials are chosen apart from the profile (format version 4): credentials.go.
	Credentials Credentials `json:"credentials,omitempty"`
	// Harnesses say which of the credentials each one uses (format version 6): harness.go.
	Harnesses map[string]Harness `json:"harnesses,omitempty"`
	// Images say whether agents run the listed images only (format version 7): images.go.
	Images *ImageRules `json:"images,omitempty"`
}

// RunDefaults are a run's limits (Go durations, such as 2h): its deadline, and how long a finished run stays
// readable before Kubernetes deletes it with its pod and grant.
type RunDefaults struct {
	Deadline         string `json:"deadline"`
	TTLAfterFinished string `json:"ttlAfterFinished"`
}

// The runs' defaults when the ConfigMap has none (an older chart).
const (
	DefaultRunDeadline = 2 * time.Hour
	DefaultRunTTL      = time.Hour
)

// RunDeadline is the default deadline of a run.
func (c *Config) RunDeadline() time.Duration {
	if c.Runs == nil {
		return DefaultRunDeadline
	}
	d, _ := time.ParseDuration(c.Runs.Deadline) // checked by ParseConfig
	return d
}

// RunTTL is how long a finished run stays.
func (c *Config) RunTTL() time.Duration {
	if c.Runs == nil {
		return DefaultRunTTL
	}
	d, _ := time.ParseDuration(c.Runs.TTLAfterFinished)
	return d
}

// Ref names an object in a namespace.
type Ref struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// Selector finds pods in a namespace by label.
type Selector struct {
	Namespace string            `json:"namespace"`
	Labels    map[string]string `json:"labels"`
}

// GitIdentity is the author and committer of the agents' commits.
type GitIdentity struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Workspace is the agent's volume: the clone and HOME.
type Workspace struct {
	Size         string `json:"size"`
	StorageClass string `json:"storageClass,omitempty"`
}

// Profile is what an agent's grant holds, which placeholders its environment carries, and which image it runs.
type Profile struct {
	// Harness is the coding agent it runs, one of the cluster's: DefaultHarness when empty (a Profile object's).
	Harness string `json:"-"`
	// Image, if set, replaces the default image (phase 7, decision 4: which images run is the cluster's choice).
	Image   string   `json:"image,omitempty"`
	Secrets []string `json:"secrets"`
	Hosts   []string `json:"hosts"`
	// RepoScoped are secrets narrowed to the agent's repository (AgentGrant scopes).
	RepoScoped []string `json:"repoScoped,omitempty"`
	// Env maps an environment variable to a placeholder (ANGBAND_PH_…), never to a value.
	Env map[string]string `json:"env"`
	// Workspace, if set, replaces the default workspace size (format version 2): a build's caches need more room.
	Workspace *ProfileWorkspace `json:"workspace,omitempty"`
	// Triggers: a Repository's trigger may use it (a Profile object's; format version 5).
	Triggers bool `json:"-"`
	// DeclaredBy is the admin who declared it through angband-api; empty for the configuration's.
	DeclaredBy string `json:"-"`
}

// ProfileWorkspace is what a profile may change of the workspace: its size.
type ProfileWorkspace struct {
	Size string `json:"size"`
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ParseConfig reads and checks the ConfigMap's content.
func ParseConfig(data string) (*Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict([]byte(data), &c); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigMapName, err)
	}
	if c.Version < MinConfigVersion || c.Version > ConfigVersion {
		return nil, fmt.Errorf("%s: format version %d, this angband reads %d to %d: upgrade angband (or the chart)", ConfigMapName, c.Version, MinConfigVersion, ConfigVersion)
	}
	var missing []string
	for name, v := range map[string]string{"image": c.Image, "caBundle": c.CABundle, "gateway.namespace": c.Gateway.Namespace,
		"gateway.name": c.Gateway.Name, "authz.namespace": c.Authz.Namespace, "forge": c.Forge, "workspace.size": c.Workspace.Size} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(c.Hosts) == 0 {
		missing = append(missing, "hosts")
	}
	if len(c.Authz.Labels) == 0 {
		missing = append(missing, "authz.labels")
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("%s: missing %s (the chart's agents values)", ConfigMapName, strings.Join(missing, ", "))
	}
	if c.Version >= 5 && c.Profiles != nil {
		return nil, fmt.Errorf("%s: format version %d has no profiles: they're Profile objects", ConfigMapName, c.Version)
	}
	if c.Version < 5 && len(c.Profiles) == 0 {
		return nil, fmt.Errorf("%s: no profile", ConfigMapName)
	}
	if c.Runs != nil {
		if c.Version < 3 {
			return nil, fmt.Errorf("%s: runs needs format version 3, this ConfigMap is version %d", ConfigMapName, c.Version)
		}
		for name, v := range map[string]string{"runs.deadline": c.Runs.Deadline, "runs.ttlAfterFinished": c.Runs.TTLAfterFinished} {
			if d, err := time.ParseDuration(v); err != nil || d <= 0 {
				return nil, fmt.Errorf("%s: %s %q: want a positive duration, such as 2h", ConfigMapName, name, v)
			}
		}
	}
	if len(c.Credentials) > 0 {
		if c.Version < 4 {
			return nil, fmt.Errorf("%s: credentials needs format version 4, this ConfigMap is version %d", ConfigMapName, c.Version)
		}
		if err := c.Credentials.check(); err != nil {
			return nil, fmt.Errorf("%s: %w", ConfigMapName, err)
		}
	}
	if c.Images != nil && c.Version < 7 {
		return nil, fmt.Errorf("%s: images needs format version 7, this ConfigMap is version %d", ConfigMapName, c.Version)
	}
	if err := c.checkHarnesses(); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigMapName, err)
	}
	if err := c.checkProfiles(ConfigMapName); err != nil {
		return nil, err
	}
	return &c, nil
}

// checkProfiles checks each profile, against the credentials too; where says where they come from.
func (c *Config) checkProfiles(where string) error {
	for _, name := range slices.Sorted(maps.Keys(c.Profiles)) {
		p := c.Profiles[name]
		if err := c.Credentials.checkProfile(p); err != nil {
			return fmt.Errorf("%s: profile %s: %w", where, name, err)
		}
		if p.Workspace != nil && c.Version < 2 {
			return fmt.Errorf("%s: profile %s: workspace needs format version 2, this ConfigMap is version %d", where, name, c.Version)
		}
		if err := p.check(); err != nil {
			return fmt.Errorf("%s: profile %s: %w", where, name, err)
		}
	}
	return nil
}

// CheckProfile checks a profile before it's saved: as the configuration's are, against its credentials too, and that
// an agent can start with it (its harness is the cluster's, and has an image), reaching no other harness's provider. The
// admission policy angband-profiles says the same. A saved one isn't held to the last at each
// reading: a harness taken out of the chart must not stop the other profiles' agents.
func (c *Config) CheckProfile(p Profile) error {
	if _, err := c.ImageOf(p); err != nil {
		return err
	}
	if err := c.Credentials.checkProfile(p); err != nil {
		return err
	}
	if err := c.checkHosts(p); err != nil {
		return err
	}
	return p.check()
}

// TriggerProfiles are the profiles a Repository's trigger may use: from format version 5 the Profiles that say so,
// before it the chart's list (older), which angband-api and angband-users were given apart.
func (c *Config) TriggerProfiles(older []string) []string {
	if c.Version < 5 {
		return older
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(c.Profiles)) {
		if c.Profiles[name].Triggers {
			out = append(out, name)
		}
	}
	return out
}

// ProfileOf is a Profile object as internal/agent uses it.
func ProfileOf(o *v1alpha1.Profile) Profile {
	p := Profile{Harness: o.Spec.Harness, Image: o.Spec.Image, Secrets: o.Spec.Secrets, Hosts: o.Spec.Hosts, RepoScoped: o.Spec.RepoScoped,
		Triggers: o.Spec.Triggers, DeclaredBy: o.Spec.DeclaredBy}
	if p.Secrets == nil {
		p.Secrets = []string{}
	}
	if len(o.Spec.Env) > 0 {
		p.Env = make(map[string]string, len(o.Spec.Env))
		for _, e := range o.Spec.Env {
			p.Env[e.Name] = e.Placeholder
		}
	}
	if o.Spec.Workspace != nil {
		p.Workspace = &ProfileWorkspace{Size: o.Spec.Workspace.Size}
	}
	return p
}

// WithProfiles fills a format 5 configuration's profiles from the Profile objects, and checks them. None is an
// error, as a ConfigMap without profiles was.
func (c *Config) WithProfiles(objects []v1alpha1.Profile) (*Config, error) {
	if c.Version < 5 {
		return c, nil
	}
	c.Profiles = make(map[string]Profile, len(objects))
	for i := range objects {
		c.Profiles[objects[i].Name] = ProfileOf(&objects[i])
	}
	if len(c.Profiles) == 0 {
		return nil, fmt.Errorf("no Profile: the chart's agents.profiles, or one an admin declares")
	}
	if err := c.checkProfiles("Profile objects"); err != nil {
		return nil, err
	}
	return c, nil
}

func (p Profile) check() error {
	if len(p.Hosts) == 0 {
		return fmt.Errorf("no hosts")
	}
	if p.Workspace != nil {
		if _, err := resource.ParseQuantity(p.Workspace.Size); err != nil {
			return fmt.Errorf("workspace size %q: %w", p.Workspace.Size, err)
		}
	}
	for _, s := range p.RepoScoped {
		if !slices.Contains(p.Secrets, s) {
			return fmt.Errorf("repoScoped %s is not one of its secrets", s)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(p.Env)) {
		v := p.Env[k]
		if !envName.MatchString(k) {
			return fmt.Errorf("env %q: not a variable name", k)
		}
		// Only placeholders: whatever a profile says, an agent can't be given a value this way.
		if !strings.HasPrefix(v, PlaceholderPrefix) || !envName.MatchString(v) {
			return fmt.Errorf("env %s: %q is not a placeholder (%s…)", k, v, PlaceholderPrefix)
		}
	}
	return nil
}

// LoadConfig reads the ConfigMap from an agents' namespace, and from format version 5 the Profile objects.
func LoadConfig(ctx context.Context, kc kubernetes.Interface, dyn dynamic.Interface, namespace string) (*Config, error) {
	cm, err := kc.CoreV1().ConfigMaps(namespace).Get(ctx, ConfigMapName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("the agents' defaults (ConfigMap %s/%s, from the chart): %w", namespace, ConfigMapName, err)
	}
	c, err := ParseConfig(cm.Data[ConfigKey])
	if err != nil || c.Version < 5 {
		return c, err
	}
	list, err := dyn.Resource(v1alpha1.ProfileResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("the profiles (Profile objects): %w", err)
	}
	objects := make([]v1alpha1.Profile, len(list.Items))
	for i := range list.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &objects[i]); err != nil {
			return nil, fmt.Errorf("Profile %s: %w", list.Items[i].GetName(), err)
		}
	}
	return c.WithProfiles(objects)
}
