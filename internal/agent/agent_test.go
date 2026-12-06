package agent

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/pod-security-admission/api"
	"k8s.io/pod-security-admission/policy"
)

// testConfig is the chart's default (deploy/charts/angband/values.yaml), with an image.
const testConfig = `
version: 1
image: example.org/agent:1
imagePullPolicy: IfNotPresent
caBundle: angband-ca
gateway: {namespace: angband-egress, name: angband-egress}
hosts: [github.com, api.github.com, api.anthropic.com]
authz: {namespace: angband-egress, labels: {app: angband-authz}}
forge: https://github.com
git: {name: angband-agent, email: angband-agent@users.noreply.github.com}
workspace: {size: 1Gi}
profiles:
  repo-rw:
    secrets: [GITHUB_APP_RW, ANTHROPIC_FEDERATED]
    hosts: [github.com, api.github.com, api.anthropic.com]
    repoScoped: [GITHUB_APP_RW]
    env:
      GITHUB_TOKEN: ANGBAND_PH_GITHUB_APP_RW
      GH_TOKEN: ANGBAND_PH_GITHUB_APP_RW
      ANTHROPIC_AUTH_TOKEN: ANGBAND_PH_ANTHROPIC_FEDERATED
`

func mustConfig(t *testing.T, s string) *Config {
	t.Helper()
	c, err := ParseConfig(s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func spec() Spec {
	return Spec{Name: "angband-spike", Namespace: "angband-agents", Owner: "AngbandSpike", Repo: "angband-spike",
		Profile: "repo-rw", ExpiresAt: time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC), GatewayIP: "10.96.0.10"}
}

func TestParseConfigRefuses(t *testing.T) {
	for name, c := range map[string]struct{ from, to, want string }{
		"another version":     {"version: 1", "version: 2", "format version 2"},
		"no image":            {"image: example.org/agent:1", `image: ""`, "missing image"},
		"an unknown field":    {"forge:", "forj: x\nforge:", "unknown field"},
		"a value in env":      {"GH_TOKEN: ANGBAND_PH_GITHUB_APP_RW", "GH_TOKEN: ghp_realvalue", "not a placeholder"},
		"a command in env":    {"GH_TOKEN: ANGBAND_PH_GITHUB_APP_RW", "GH_TOKEN: ANGBAND_PH_X;rm", "not a placeholder"},
		"a bad variable name": {"GH_TOKEN: ANGBAND", "GH-TOKEN: ANGBAND", "not a variable name"},
		"scoped, not granted": {"repoScoped: [GITHUB_APP_RW]", "repoScoped: [GITHUB_TOKEN]", "not one of its secrets"},
	} {
		t.Run(name, func(t *testing.T) {
			s := strings.Replace(testConfig, c.from, c.to, 1)
			if s == testConfig {
				t.Fatalf("the test's replacement %q didn't apply", c.from)
			}
			_, err := ParseConfig(s)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
	if _, err := ParseConfig(testConfig); err != nil {
		t.Fatalf("the control (the config unchanged) was refused: %v", err)
	}
	noProfile := testConfig[:strings.Index(testConfig, "profiles:")] + "profiles: {}\n"
	if _, err := ParseConfig(noProfile); err == nil || !strings.Contains(err.Error(), "no profile") {
		t.Errorf("no profile: %v", err)
	}
}

func TestRepoAndName(t *testing.T) {
	for _, s := range []string{"AngbandSpike/angband-spike", "o/r.go", "a-b/c_d"} {
		if _, _, err := ParseRepo(s); err != nil {
			t.Errorf("%s refused: %v", s, err)
		}
	}
	for _, s := range []string{"angband-spike", "a/b/c", "o/", "/r", "o/r;x", "o/$(x)", "o/.git", "-o/r", "o/r s"} {
		if _, _, err := ParseRepo(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
	if n, err := Name("Angband-Spike"); err != nil || n != "angband-spike" {
		t.Errorf("Name = %q, %v", n, err)
	}
	for _, r := range []string{"repo.go", "my_repo", strings.Repeat("a", 51)} {
		if _, err := Name(r); err == nil {
			t.Errorf("Name(%q) accepted", r)
		}
	}
}

func TestGrant(t *testing.T) {
	g, err := Grant(mustConfig(t, testConfig), spec())
	if err != nil {
		t.Fatal(err)
	}
	if g.Name != "angband-spike" || g.Namespace != "angband-agents" || g.Labels[LabelAgent] != "angband-spike" {
		t.Errorf("metadata %+v", g.ObjectMeta)
	}
	if got := strings.Join(g.Spec.Secrets, ","); got != "GITHUB_APP_RW,ANTHROPIC_FEDERATED" {
		t.Errorf("secrets %s", got)
	}
	if sc := g.Spec.Scopes; len(sc) != 1 || len(sc["GITHUB_APP_RW"].Repositories) != 1 || sc["GITHUB_APP_RW"].Repositories[0] != "angband-spike" {
		t.Errorf("scopes %+v", sc)
	}
	if g.Spec.ExpiresAt == nil || !g.Spec.ExpiresAt.Time.Equal(spec().ExpiresAt) {
		t.Errorf("expiresAt %v", g.Spec.ExpiresAt)
	}
	s := spec()
	s.Profile = "admin"
	if _, err := Grant(mustConfig(t, testConfig), s); err == nil || !strings.Contains(err.Error(), "repo-rw") {
		t.Errorf("an unknown profile: %v (want the list of profiles)", err)
	}
}

// TestStatefulSet checks the agent's pod with Kubernetes' own Pod Security evaluator (restricted), and that it can
// hold nothing but placeholders.
func TestStatefulSet(t *testing.T) {
	c := mustConfig(t, testConfig)
	sts, err := StatefulSet(c, spec())
	if err != nil {
		t.Fatal(err)
	}
	pod := sts.Spec.Template
	ev, err := policy.NewEvaluator(policy.DefaultChecks(), nil)
	if err != nil {
		t.Fatal(err)
	}
	restricted := api.LevelVersion{Level: api.LevelRestricted, Version: api.LatestVersion()}
	check := func(p *corev1.PodSpec) []string {
		var bad []string
		for _, r := range ev.EvaluatePod(restricted, &pod.ObjectMeta, p) {
			if !r.Allowed {
				bad = append(bad, r.ForbiddenReason+": "+r.ForbiddenDetail)
			}
		}
		return bad
	}
	if bad := check(&pod.Spec); len(bad) > 0 {
		t.Errorf("not PSA restricted: %v", bad)
	}
	// The control: the evaluator does refuse a pod that loses a restricted setting.
	loose := pod.Spec.DeepCopy()
	loose.Containers[0].SecurityContext.AllowPrivilegeEscalation = nil
	if len(check(loose)) == 0 {
		t.Error("control: the evaluator accepted a container without allowPrivilegeEscalation=false")
	}

	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Error("the pod mounts a service account token")
	}
	for _, v := range pod.Spec.Volumes {
		if v.Secret != nil || v.Projected != nil || v.CSI != nil {
			t.Errorf("volume %s can carry a secret", v.Name)
		}
	}
	ctr := pod.Spec.Containers[0]
	if len(ctr.EnvFrom) > 0 {
		t.Error("envFrom")
	}
	env := map[string]string{}
	for _, e := range ctr.Env {
		if e.ValueFrom != nil {
			t.Errorf("env %s: valueFrom", e.Name)
		}
		env[e.Name] = e.Value
	}
	for k, want := range map[string]string{"GITHUB_TOKEN": "ANGBAND_PH_GITHUB_APP_RW", "GH_TOKEN": "ANGBAND_PH_GITHUB_APP_RW",
		"ANTHROPIC_AUTH_TOKEN": "ANGBAND_PH_ANTHROPIC_FEDERATED", "SSL_CERT_FILE": "/etc/angband/ca.crt", "HOME": "/workspace/home",
		"JAVA_TOOL_OPTIONS": "-Djavax.net.ssl.trustStore=/etc/angband/ca.p12 -Djavax.net.ssl.trustStoreType=PKCS12"} {
		if env[k] != want {
			t.Errorf("env %s = %q, want %q", k, env[k], want)
		}
	}
	if h := pod.Spec.HostAliases; len(h) != 1 || h[0].IP != "10.96.0.10" || len(h[0].Hostnames) != 3 {
		t.Errorf("hostAliases %+v", h)
	}
	if pod.Labels[LabelAgent] != "angband-spike" || sts.Spec.Selector.MatchLabels[LabelAgent] != "angband-spike" {
		t.Error("the agent label (angband-authz's caller identity) is missing")
	}
	if sts.Annotations[AnnotationRepo] != "AngbandSpike/angband-spike" || sts.Name != "agent-angband-spike" {
		t.Errorf("metadata %+v", sts.ObjectMeta)
	}
	if r := sts.Spec.PersistentVolumeClaimRetentionPolicy; r == nil || r.WhenDeleted != "Delete" {
		t.Error("the workspace must go with the agent")
	}
	if got := CloneURL(c, spec()); got != "https://github.com/AngbandSpike/angband-spike" {
		t.Errorf("clone URL %s", got)
	}
}
