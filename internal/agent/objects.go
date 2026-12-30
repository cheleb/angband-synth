package agent

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

const (
	// LabelAgent is the agent's name on its pod (angband-authz's caller identity), grant, StatefulSet and volume.
	LabelAgent = "angband.io/agent"
	// AnnotationRepo records owner/repo on the StatefulSet (a name can't be reused for another repository) and on the
	// grant (angband-authz checks the organization's access on its owner).
	AnnotationRepo = "angband.io/repo"
	// Container is the agent's container; Workspace is where its volume is mounted.
	Container    = "agent"
	WorkspaceDir = "/workspace"
	caDir        = "/etc/angband"
	uid          = 10001
)

// Spec is one agent: which repository, which profile, until when.
type Spec struct {
	Name      string // the grant's and the agent's name (Name(repo) by default)
	Namespace string
	Owner     string
	Repo      string
	Profile   string
	ExpiresAt time.Time
	GatewayIP string // the gateway Service's ClusterIP, for hostAliases
	// Credentials choose, per provider, the credential added to the profile (format 4; default: the provider's).
	Credentials map[string]string
	// Scoped is how the grant's scopes name the repository (Installations.ScopeName); "" is Repo, the short name.
	Scoped string
	// Project tells the agent its organization's Google Cloud project (googleEnv): IDs, the one thing in its environment
	// that is neither the cluster's configuration nor a placeholder.
	Project map[string]string
}

var (
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	ghName   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// ParseRepo splits owner/repo and checks both parts (they reach a URL and a shell command in the agent).
func ParseRepo(s string) (owner, repo string, err error) {
	owner, repo, ok := strings.Cut(s, "/")
	if !ok || !ghName.MatchString(owner) || !ghName.MatchString(repo) || strings.HasPrefix(repo, ".") || strings.HasPrefix(owner, "-") {
		return "", "", refuse(Invalid, "%q: want owner/repo", s)
	}
	return owner, repo, nil
}

// Name is an agent's default name: the repository's, lower-cased. It must be a DNS label of at most 50
// characters (the StatefulSet's pod is agent-<name>-0).
func Name(repo string) (string, error) {
	n := strings.ToLower(repo)
	if err := CheckName(n); err != nil {
		return "", fmt.Errorf("repo %s doesn't make an agent name (%w): give one with --name", repo, err)
	}
	return n, nil
}

// CheckName checks an agent name.
func CheckName(n string) error {
	if len(n) > 50 || !dnsLabel.MatchString(n) {
		return refuse(Invalid, "%q is not a lower-case DNS label of at most 50 characters", n)
	}
	return nil
}

// StatefulSetName and PodName are the agent's objects.
func StatefulSetName(name string) string { return "agent-" + name }
func PodName(name string) string         { return StatefulSetName(name) + "-0" }

// Labels are on every object of the agent.
func Labels(name string) map[string]string {
	return map[string]string{"app": "angband-agent", LabelAgent: name}
}

func (s Spec) check(c *Config) (Profile, error) {
	if err := CheckName(s.Name); err != nil {
		return Profile{}, err
	}
	if s.Namespace == "" || s.Owner == "" || s.Repo == "" || s.GatewayIP == "" || s.ExpiresAt.IsZero() {
		return Profile{}, fmt.Errorf("agent %s: incomplete spec", s.Name)
	}
	p, err := c.Profile(s.Profile)
	if err != nil {
		return Profile{}, err
	}
	// The profile plus one credential per provider of its harness: the grant and the environment are built from both.
	return c.resolve(p, s.Credentials)
}

// Profile is a profile an agent may start with, or why it can't.
func (c *Config) Profile(name string) (Profile, error) {
	p, ok := c.Profiles[name]
	if !ok {
		return Profile{}, refuse(Invalid, "no profile %q (the cluster has %s)", name, strings.Join(slices.Sorted(maps.Keys(c.Profiles)), ", "))
	}
	// A GitHub App secret reaches the agent's repository only (decision 33): angband-authz refuses it unscoped, and
	// angband-api asks GitHub about the repository for the scoped ones. Said here, with the profile's name.
	for _, x := range p.Secrets {
		if strings.HasPrefix(x, "GITHUB_APP_") && !slices.Contains(p.RepoScoped, x) {
			return Profile{}, refuse(Invalid, "profile %s holds %s without scoping it to the repository (repoScoped): a GitHub App secret reaches the agent's repository only", name, x)
		}
	}
	return p, nil
}

// Grant is the agent's AgentGrant: the profile's secrets and hosts, the repo-scoped secrets narrowed to its
// repository, until ExpiresAt.
func Grant(c *Config, s Spec) (*v1alpha1.AgentGrant, error) {
	p, err := s.check(c)
	if err != nil {
		return nil, err
	}
	g := &v1alpha1.AgentGrant{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "AgentGrant"},
		ObjectMeta: metav1.ObjectMeta{Name: s.Name, Namespace: s.Namespace, Labels: Labels(s.Name),
			Annotations: map[string]string{AnnotationRepo: s.Owner + "/" + s.Repo}},
		Spec: v1alpha1.AgentGrantSpec{
			Secrets:   slices.Clone(p.Secrets),
			Hosts:     slices.Clone(p.Hosts),
			ExpiresAt: ptr.To(metav1.NewTime(s.ExpiresAt.UTC().Truncate(time.Second))),
		},
	}
	if g.Spec.Secrets == nil {
		g.Spec.Secrets = []string{}
	}
	for _, sec := range p.RepoScoped {
		if g.Spec.Scopes == nil {
			g.Spec.Scopes = map[string]v1alpha1.Scope{}
		}
		g.Spec.Scopes[sec] = v1alpha1.Scope{Repositories: []string{cmp.Or(s.Scoped, s.Repo)}}
	}
	return g, nil
}

// workspaceSize is the profile's workspace size, or the default.
func workspaceSize(c *Config, p Profile) (resource.Quantity, error) {
	want := c.Workspace.Size
	if p.Workspace != nil {
		want = p.Workspace.Size
	}
	size, err := resource.ParseQuantity(want)
	if err != nil {
		return resource.Quantity{}, fmt.Errorf("workspace size %q: %w", want, err)
	}
	return size, nil
}

// pointlessHosts are what harnesses call with no way to turn it off, and work without. No agent reaches them anyway, but
// waiting for that is long (plans/antigravity-harness.md): agy's telemetry, which ends each of its runs 5 s late (18a), and
// on Vertex AI, who it runs as and its list of models, a minute at each start (18d3).
var pointlessHosts = []string{"play.googleapis.com", "www.googleapis.com", "businessaicode.googleapis.com"}

// hostAliases send the providers' hosts to the gateway, and the pointless ones nowhere: refused at once, in the pod
// itself. The default harness has its own switch, in its image: its pods don't change.
func hostAliases(c *Config, p Profile, gatewayIP string) []corev1.HostAlias {
	out := []corev1.HostAlias{{IP: gatewayIP, Hostnames: slices.Clone(c.Hosts)}}
	if cmp.Or(p.Harness, DefaultHarness) == DefaultHarness {
		return out
	}
	none := slices.DeleteFunc(slices.Clone(pointlessHosts), func(h string) bool { return slices.Contains(c.Hosts, h) })
	if len(none) > 0 {
		out = append(out, corev1.HostAlias{IP: "127.0.0.1", Hostnames: none})
	}
	return out
}

// podSpec is the pod of an agent and of a run (one definition, so a change reaches both): not in the mesh, PSA
// restricted, trusting only Angband's CA, placeholders only, the workspace at WorkspaceDir (a volume named
// "workspace" the caller provides), running command.
func podSpec(c *Config, p Profile, s Spec, command []string) corev1.PodSpec {
	ca := caDir + "/ca.crt"
	// Java ignores SSL_CERT_FILE: the same bundle, as PKCS12 (trust-manager writes both), for every JVM in the pod.
	// A JVM reads it once, at its first TLS connection (docs/guide/06-agents.md, CA rotation).
	javaTrust := "-Djavax.net.ssl.trustStore=" + caDir + "/ca.p12 -Djavax.net.ssl.trustStoreType=PKCS12"
	env := []corev1.EnvVar{
		{Name: "HOME", Value: WorkspaceDir + "/home"},
		{Name: "SSL_CERT_FILE", Value: ca}, {Name: "CURL_CA_BUNDLE", Value: ca}, {Name: "GIT_SSL_CAINFO", Value: ca},
		{Name: "NODE_OPTIONS", Value: "--use-openssl-ca"}, // Node: SSL_CERT_FILE, so only Angband's CA
		{Name: "JAVA_TOOL_OPTIONS", Value: javaTrust},
		{Name: "GH_NO_UPDATE_NOTIFIER", Value: "1"}, {Name: "GH_PROMPT_DISABLED", Value: "1"},
		// A harness's own settings (claude's, for one) belong to the image that carries it, not here.
		// git's credential helper through the environment (no file): the password is the GitHub placeholder.
		{Name: "GIT_CONFIG_COUNT", Value: "1"}, {Name: "GIT_CONFIG_KEY_0", Value: "credential.helper"},
		{Name: "GIT_CONFIG_VALUE_0", Value: `!f() { echo username=x-access-token; echo "password=$GITHUB_TOKEN"; }; f`},
		{Name: "GIT_AUTHOR_NAME", Value: c.Git.Name}, {Name: "GIT_AUTHOR_EMAIL", Value: c.Git.Email},
		{Name: "GIT_COMMITTER_NAME", Value: c.Git.Name}, {Name: "GIT_COMMITTER_EMAIL", Value: c.Git.Email},
	}
	for _, k := range slices.Sorted(maps.Keys(p.Env)) {
		env = append(env, corev1.EnvVar{Name: k, Value: p.Env[k]})
	}
	for _, k := range slices.Sorted(maps.Keys(s.Project)) {
		env = append(env, corev1.EnvVar{Name: k, Value: s.Project[k]})
	}
	pod := corev1.PodSpec{
		AutomountServiceAccountToken: ptr.To(false),
		EnableServiceLinks:           ptr.To(false),
		HostAliases:                  hostAliases(c, p, s.GatewayIP),
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To[int64](uid), RunAsGroup: ptr.To[int64](uid), FSGroup: ptr.To[int64](uid),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		TerminationGracePeriodSeconds: ptr.To[int64](10),
		Containers: []corev1.Container{{
			Name: Container, Image: p.Image, ImagePullPolicy: corev1.PullPolicy(c.ImagePullPolicy), Env: env,
			Command:    command,
			WorkingDir: WorkspaceDir,
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false), ReadOnlyRootFilesystem: ptr.To(true),
				Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "ca", MountPath: caDir, ReadOnly: true},
				{Name: "workspace", MountPath: WorkspaceDir},
				{Name: "tmp", MountPath: "/tmp"},
			},
		}},
		Volumes: []corev1.Volume{
			{Name: "ca", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: c.CABundle}}}},
			{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		},
	}
	return pod
}

// StatefulSet is the agent: one pod, with a workspace volume for the clone and HOME (kept across restarts, deleted
// with the agent).
func StatefulSet(c *Config, s Spec) (*appsv1.StatefulSet, error) {
	p, err := s.check(c)
	if err != nil {
		return nil, err
	}
	size, err := workspaceSize(c, p)
	if err != nil {
		return nil, err
	}
	labels := Labels(s.Name)
	// Exit at once on SIGTERM (sleep as PID 1 would ignore it and hold the pod for the grace period).
	pod := podSpec(c, p, s, []string{"sh", "-c", `mkdir -p ` + WorkspaceDir + `/home; trap "exit 0" TERM; sleep infinity & wait`})
	claim := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "workspace", Labels: labels},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}},
		},
	}
	if c.Workspace.StorageClass != "" {
		claim.Spec.StorageClassName = ptr.To(c.Workspace.StorageClass)
	}
	return &appsv1.StatefulSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
		ObjectMeta: metav1.ObjectMeta{Name: StatefulSetName(s.Name), Namespace: s.Namespace, Labels: labels,
			Annotations: map[string]string{AnnotationRepo: s.Owner + "/" + s.Repo, AnnotationHarness: p.harnessName()}},
		Spec: appsv1.StatefulSetSpec{
			Replicas:    ptr.To[int32](1),
			ServiceName: "angband-agents",
			Selector:    &metav1.LabelSelector{MatchLabels: map[string]string{LabelAgent: s.Name}},
			PersistentVolumeClaimRetentionPolicy: &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
				WhenDeleted: appsv1.DeletePersistentVolumeClaimRetentionPolicyType,
				WhenScaled:  appsv1.RetainPersistentVolumeClaimRetentionPolicyType,
			},
			Template:             corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: pod},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{claim},
		},
	}, nil
}

// CloneURL is where the agent clones its repository from.
func CloneURL(c *Config, s Spec) string {
	return strings.TrimSuffix(c.Forge, "/") + "/" + s.Owner + "/" + s.Repo
}
