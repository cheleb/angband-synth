package agent

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/pod-security-admission/api"
	"k8s.io/pod-security-admission/policy"
)

func runSpec() RunSpec {
	s := spec()
	s.Name = "angband-spike-k3x9q"
	return RunSpec{Spec: s, Deadline: 2 * time.Hour, TTL: time.Hour, Command: []string{"make", "test"},
		Labels: map[string]string{"angband.io/issue": "AngbandSpike.angband-spike.7"}}
}

func TestRunName(t *testing.T) {
	re := regexp.MustCompile(`^angband-spike-[a-z0-9]{5}$`)
	a, err := RunName("angband-spike")
	if err != nil || !re.MatchString(a) {
		t.Fatalf("%q, %v", a, err)
	}
	if b, _ := RunName("angband-spike"); b == a {
		t.Errorf("two runs, one name: %s", a)
	}
	long, err := RunName(strings.Repeat("a", 60) + "-")
	if err != nil || len(long) > 50 || CheckName(long) != nil {
		t.Errorf("a long base: %q, %v", long, err)
	}
}

// TestJob checks the run's pod as the agent's (TestStatefulSet): Kubernetes' Pod Security evaluator, placeholders
// only; and what makes it a run: one pod never restarted, its deadline, its time to live, its fresh workspace, its
// labels, and no ArgoCD marker anywhere.
func TestJob(t *testing.T) {
	c := mustConfig(t, testConfig)
	j, err := Job(c, runSpec())
	if err != nil {
		t.Fatal(err)
	}
	pod := j.Spec.Template
	ev, err := policy.NewEvaluator(policy.DefaultChecks(), nil)
	if err != nil {
		t.Fatal(err)
	}
	restricted := api.LevelVersion{Level: api.LevelRestricted, Version: api.LatestVersion()}
	for _, r := range ev.EvaluatePod(restricted, &pod.ObjectMeta, &pod.Spec) {
		if !r.Allowed {
			t.Errorf("not PSA restricted: %s: %s", r.ForbiddenReason, r.ForbiddenDetail)
		}
	}
	if *j.Spec.BackoffLimit != 0 || pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Error("a run is one pod, never restarted")
	}
	if *j.Spec.ActiveDeadlineSeconds != 7200 || *j.Spec.TTLSecondsAfterFinished != 3600 {
		t.Errorf("deadline %d, ttl %d", *j.Spec.ActiveDeadlineSeconds, *j.Spec.TTLSecondsAfterFinished)
	}
	var ws *corev1.Volume
	for i, v := range pod.Spec.Volumes {
		if v.Name == "workspace" {
			ws = &pod.Spec.Volumes[i]
		}
		if v.Secret != nil || v.Projected != nil || v.CSI != nil {
			t.Errorf("volume %s can carry a secret", v.Name)
		}
	}
	if ws == nil || ws.EmptyDir == nil || ws.EmptyDir.SizeLimit.String() != "1Gi" {
		t.Errorf("workspace %+v: want an emptyDir of the workspace size", ws)
	}
	for _, l := range []map[string]string{j.Labels, pod.Labels} {
		if l[LabelAgent] != "angband-spike-k3x9q" || l[LabelRun] != "true" || l["angband.io/issue"] != "AngbandSpike.angband-spike.7" {
			t.Errorf("labels %v", l)
		}
	}
	cmd := pod.Spec.Containers[0].Command
	if cmd[0] != "sh" || cmd[4] != "1 2" || cmd[5] != "https://github.com/AngbandSpike/angband-spike" || cmd[6] != "angband-spike" ||
		cmd[7] != HarnessDir || cmd[8] != "claude" || !slices.Equal(cmd[9:], []string{"make", "test"}) {
		t.Errorf("command %q: the wrapper, then the contract versions, the clone URL, the directory, the harness and the command", cmd)
	}
	if j.Annotations[AnnotationHarness] != "claude" {
		t.Errorf("annotations %v: want its harness", j.Annotations)
	}
	g, err := RunGrant(c, runSpec())
	if err != nil {
		t.Fatal(err)
	}
	if g.Labels[LabelRun] != "true" || g.Name != j.Name || g.Spec.Scopes["GITHUB_APP_RW"].Repositories[0] != "angband-spike" {
		t.Errorf("grant %+v", g.ObjectMeta)
	}
	// Phase 7, decision 7: nothing built here carries ArgoCD's tracking marker (ArgoCD would prune it at its next sync).
	sts, err := StatefulSet(c, spec())
	if err != nil {
		t.Fatal(err)
	}
	ag, _ := Grant(c, spec())
	for name, meta := range map[string][2]map[string]string{"job": {j.Labels, j.Annotations}, "job pod": {pod.Labels, pod.Annotations},
		"run grant": {g.Labels, g.Annotations}, "statefulset": {sts.Labels, sts.Annotations},
		"agent pod": {sts.Spec.Template.Labels, sts.Spec.Template.Annotations}, "agent grant": {ag.Labels, ag.Annotations}} {
		for _, m := range argoMarkers {
			if _, ok := meta[0][m]; ok {
				t.Errorf("%s: label %s", name, m)
			}
			if _, ok := meta[1][m]; ok {
				t.Errorf("%s: annotation %s", name, m)
			}
		}
	}
}

func TestJobRefuses(t *testing.T) {
	c := mustConfig(t, testConfig)
	for name, edit := range map[string]func(*RunSpec){
		"no command":           func(r *RunSpec) { r.Command = nil },
		"no deadline":          func(r *RunSpec) { r.Deadline = 0 },
		"Angband's label":      func(r *RunSpec) { r.Labels = map[string]string{LabelAgent: "other"} },
		"ArgoCD's marker":      func(r *RunSpec) { r.Labels = map[string]string{"app.kubernetes.io/instance": "angband"} },
		"an unknown profile":   func(r *RunSpec) { r.Profile = "admin" },
		"the Job's own label":  func(r *RunSpec) { r.Labels = map[string]string{LabelJobName: "x"} },
		"the run label, unset": func(r *RunSpec) { r.Labels = map[string]string{LabelRun: "false"} },
		"ArgoCD's annotation":  func(r *RunSpec) { r.Annotations = map[string]string{"argocd.argoproj.io/tracking-id": "x"} },
		"the repo annotation":  func(r *RunSpec) { r.Annotations = map[string]string{AnnotationRepo: "other/repo"} },
	} {
		r := runSpec()
		edit(&r)
		if _, err := Job(c, r); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := RunGrant(c, r); err == nil {
			t.Errorf("%s: grant accepted", name)
		}
	}
	if _, err := Job(c, runSpec()); err != nil {
		t.Fatalf("the control was refused: %v", err)
	}
}

func TestParseConfigRuns(t *testing.T) {
	c := mustConfig(t, testConfig)
	if c.RunDeadline() != 2*time.Hour || c.RunTTL() != time.Hour {
		t.Errorf("%s, %s", c.RunDeadline(), c.RunTTL())
	}
	old := mustConfig(t, strings.Replace(noRuns, "version: 3\n", "version: 2\n", 1))
	if old.RunDeadline() != DefaultRunDeadline || old.RunTTL() != DefaultRunTTL {
		t.Error("an older ConfigMap gets the defaults")
	}
	for name, s := range map[string]string{
		"runs in version 2":   strings.Replace(noRuns, "version: 3\n", "version: 2\nruns: {deadline: 2h, ttlAfterFinished: 1h}\n", 1),
		"a bad deadline":      strings.Replace(testConfig, "deadline: 2h", "deadline: soon", 1),
		"a negative lifetime": strings.Replace(testConfig, "ttlAfterFinished: 1h", "ttlAfterFinished: -1h", 1),
	} {
		if _, err := ParseConfig(s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestWrapper runs the run's wrapper with sh, against a local repository, the workspace in a temporary directory:
// the contract first, then the clone, then the command in the clone, its exit code its own; the wrapper's failures
// exit ExitWrapper; the command's arguments stay arguments.
func TestWrapper(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, "origin")
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	contract := filepath.Join(dir, "contract")
	if err := os.WriteFile(contract, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	harnesses := filepath.Join(dir, "harnesses") // the image's; the profile wants "other"
	var env []string                             // extra environment for the next runs
	run := func(t *testing.T, contractFile, versions string, command ...string) (int, string) {
		t.Helper()
		ws := t.TempDir()
		script := strings.ReplaceAll(wrapper, WorkspaceDir, ws)
		args := append([]string{"-c", script, contractFile, versions, repo, "repo", harnesses, "other"}, command...)
		cmd := exec.Command("sh", args...)
		cmd.Env = append(append(os.Environ(), "HOME="+filepath.Join(ws, "home")), env...)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, string(out)
	}
	if code, out := run(t, contract, "1", "sh", "-c", `git log --oneline -1 >/dev/null && basename "$PWD" && exit 7`); code != 7 || strings.TrimSpace(out) != "repo" {
		t.Errorf("the command in the clone: exit %d, %q (want 7, repo)", code, out)
	}
	if code, out := run(t, contract, "1", "printf", "%s|", "$(echo injected)", "a b"); code != 0 || out != "$(echo injected)|a b|" {
		t.Errorf("arguments: %q (want them untouched)", out)
	}
	if code, out := run(t, filepath.Join(dir, "none"), "1", "true"); code != ExitWrapper || !strings.Contains(out, "contract (none") {
		t.Errorf("no contract: exit %d, %q", code, out)
	}
	if code, out := run(t, contract, "2 3", "true"); code != ExitWrapper || !strings.Contains(out, "contract (1,") {
		t.Errorf("an unsupported version: exit %d, %q", code, out)
	}
	if code, _ := run(t, contract, "1 2", "true"); code != 0 {
		t.Errorf("a supported version among several: exit %d", code)
	}
	// From version 2, the image has the profile's harness, or nothing is cloned. Version 1, above, doesn't say.
	contract2 := filepath.Join(dir, "contract2")
	if err := os.WriteFile(contract2, []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := run(t, contract2, "1 2", "true"); code != ExitWrapper || !strings.Contains(out, "angband: the image has no harness, not other") {
		t.Errorf("an image with no harness: exit %d, %q", code, out)
	}
	entry(t, harnesses, "claude", 0o755)
	entry(t, harnesses, "other", 0o644) // not a program
	if code, out := run(t, contract2, "1 2", "true"); code != ExitWrapper || !strings.Contains(out, "angband: the image has claude, not other") {
		t.Errorf("an image with another harness: exit %d, %q", code, out)
	}
	entry(t, harnesses, "other", 0o755)
	if code, out := run(t, contract2, "1 2", "echo", "ran"); code != 0 || out != "ran\n" {
		t.Errorf("an image with both: exit %d, %q", code, out)
	}
	// The network wait (7d's step 7: a new pod's network not ready at its first instant). A failure that isn't the
	// connection's is reported at once, with git's own line; a connection that fails is tried again each second.
	saved := repo
	repo = filepath.Join(dir, "missing")
	start := time.Now()
	if code, out := run(t, contract, "1", "true"); code != ExitWrapper || !strings.Contains(out, "angband: clone "+repo+" failed: fatal:") ||
		!strings.Contains(out, "does not exist") || time.Since(start) > 3*time.Second {
		t.Errorf("a missing repository: exit %d in %s, %q (want at once, with git's reason)", code, time.Since(start), out)
	}
	// A server that isn't listening yet: refused connections, then a clone once it listens (git's dumb HTTP over a
	// file server: no network needed).
	bare := filepath.Join(dir, "served.git")
	for _, args := range [][]string{{"clone", "-q", "--bare", saved, bare}, {"-C", bare, "update-server-info"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	repo = "http://" + addr + "/served.git"
	env = []string{"ANGBAND_NETWORK_WAIT=3"}
	start = time.Now()
	if code, out := run(t, contract, "1", "true"); code != ExitWrapper || !strings.Contains(out, "the network wasn't ready after 3s") || time.Since(start) < 3*time.Second {
		t.Errorf("nothing listening: exit %d in %s, %q (want a wait of 3s, then the reason)", code, time.Since(start), out)
	}
	env = []string{"ANGBAND_NETWORK_WAIT=20"}
	srv := &http.Server{Handler: http.FileServer(http.Dir(dir))}
	go func() {
		time.Sleep(1500 * time.Millisecond)
		if l, err := net.Listen("tcp", addr); err == nil {
			_ = srv.Serve(l)
		}
	}()
	t.Cleanup(func() { _ = srv.Close() })
	if code, out := run(t, contract, "1", "sh", "-c", "git log --oneline -1 >/dev/null && echo cloned"); code != 0 || !strings.Contains(out, "cloned") ||
		!strings.Contains(out, "the network was ready after") {
		t.Errorf("a server that starts listening late: exit %d, %q", code, out)
	}
	repo, env = saved, nil
}

// TestRunState: only the Job says a run ended. The race CI found (T105): at the deadline the pod is Failed before the
// Job's condition says DeadlineExceeded; the run must read Ending then, never Failed.
func TestRunState(t *testing.T) {
	cond := func(typ batchv1.JobConditionType, reason string) *batchv1.Job {
		return &batchv1.Job{Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: typ, Status: corev1.ConditionTrue, Reason: reason}}}}
	}
	pod := func(ph corev1.PodPhase) *corev1.Pod { return &corev1.Pod{Status: corev1.PodStatus{Phase: ph}} }
	none := &batchv1.Job{}
	for name, c := range map[string]struct {
		j    *batchv1.Job
		p    *corev1.Pod
		want string
	}{
		"no pod yet":                         {none, nil, "Pending"},
		"running":                            {none, pod(corev1.PodRunning), "Running"},
		"the pod failed, the Job not yet":    {none, pod(corev1.PodFailed), "Ending"},
		"the pod succeeded, the Job not yet": {none, pod(corev1.PodSucceeded), "Ending"},
		"the deadline, first signal":         {cond(batchv1.JobFailureTarget, batchv1.JobReasonDeadlineExceeded), pod(corev1.PodFailed), "DeadlineExceeded"},
		"the deadline":                       {cond(batchv1.JobFailed, batchv1.JobReasonDeadlineExceeded), nil, "DeadlineExceeded"},
		"a failure, first signal":            {cond(batchv1.JobFailureTarget, batchv1.JobReasonBackoffLimitExceeded), pod(corev1.PodFailed), "Failed"},
		"a failure":                          {cond(batchv1.JobFailed, batchv1.JobReasonBackoffLimitExceeded), pod(corev1.PodFailed), "Failed"},
		"a success, first signal":            {cond(batchv1.JobSuccessCriteriaMet, ""), pod(corev1.PodSucceeded), "Succeeded"},
		"a success":                          {cond(batchv1.JobComplete, ""), nil, "Succeeded"},
	} {
		if got := runState(c.j, c.p); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// A failed Job has no completion time: its end is its Failed condition's (step 7's run showed 12 minutes for 4 s).
func TestRunEnd(t *testing.T) {
	at := metav1.NewTime(time.Date(2026, 12, 8, 19, 15, 46, 0, time.UTC))
	failed := &batchv1.Job{Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: at}}}}
	if got := runEnd(failed); !got.Equal(at.Time) {
		t.Errorf("failed: %s, want %s", got, at.Time)
	}
	done := &batchv1.Job{Status: batchv1.JobStatus{CompletionTime: &at}}
	if got := runEnd(done); !got.Equal(at.Time) {
		t.Errorf("complete: %s", got)
	}
	if got := runEnd(&batchv1.Job{}); !got.IsZero() {
		t.Errorf("running: %s, want zero", got)
	}
}

// TestCredentials (7g decision 6): one credential per provider is added to the profile, the default or the one asked
// for; the grant and the environment get it, a run's as an agent's.
func TestCredentials(t *testing.T) {
	c := mustConfig(t, testConfig)
	envOf := func(spec corev1.PodSpec) map[string]string {
		m := map[string]string{}
		for _, e := range spec.Containers[0].Env {
			m[e.Name] = e.Value
		}
		return m
	}
	for name, cc := range map[string]struct {
		asked             map[string]string
		secret, variable  string
		notSecret, notVar string
	}{
		"the default": {nil, "ANTHROPIC_FEDERATED", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_OAUTH", "CLAUDE_CODE_OAUTH_TOKEN"},
		"federated":   {map[string]string{"anthropic": "federated"}, "ANTHROPIC_FEDERATED", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_OAUTH", "CLAUDE_CODE_OAUTH_TOKEN"},
		"personal":    {map[string]string{"anthropic": "personal"}, "CLAUDE_OAUTH", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_FEDERATED", "ANTHROPIC_AUTH_TOKEN"},
	} {
		s := spec()
		s.Credentials = cc.asked
		g, err := Grant(c, s)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sts, err := StatefulSet(c, s)
		if err != nil {
			t.Fatal(err)
		}
		r := runSpec()
		r.Credentials = cc.asked
		j, err := Job(c, r)
		if err != nil {
			t.Fatal(err)
		}
		for _, env := range []map[string]string{envOf(sts.Spec.Template.Spec), envOf(j.Spec.Template.Spec)} {
			if env[cc.variable] == "" || env[cc.notVar] != "" || env["GITHUB_TOKEN"] != "ANGBAND_PH_GITHUB_APP_RW" {
				t.Errorf("%s: env %v: want %s and not %s", name, env, cc.variable, cc.notVar)
			}
		}
		if !slices.Contains(g.Spec.Secrets, cc.secret) || slices.Contains(g.Spec.Secrets, cc.notSecret) || !slices.Contains(g.Spec.Secrets, "GITHUB_APP_RW") ||
			!slices.Contains(g.Spec.Hosts, "api.anthropic.com") {
			t.Errorf("%s: grant %v %v", name, g.Spec.Secrets, g.Spec.Hosts)
		}
	}
	for name, asked := range map[string]map[string]string{
		"an unknown choice":   {"anthropic": "sso"},
		"an unknown provider": {"gemini": "personal"},
	} {
		s := spec()
		s.Credentials = asked
		if _, err := Grant(c, s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// An older ConfigMap (no credentials): the profile as it is, and a credential asked for is refused, saying why.
	old := mustConfig(t, strings.Replace(noRuns, "version: 3\n", "version: 3\n", 1))
	s := spec()
	if g, err := Grant(old, s); err != nil || slices.Contains(g.Spec.Secrets, "ANTHROPIC_FEDERATED") {
		t.Errorf("format 3, nothing asked: %v, %v", g, err)
	}
	s.Credentials = map[string]string{"anthropic": "personal"}
	if _, err := Grant(old, s); err == nil || !strings.Contains(err.Error(), "upgrade the chart") {
		t.Errorf("format 3, a credential asked for: %v", err)
	}
	if _, err := ParseCredentialFlags([]string{"anthropic"}); err == nil {
		t.Error("--credential anthropic: accepted")
	}
	if _, err := ParseCredentialFlags([]string{"anthropic=a", "anthropic=b"}); err == nil {
		t.Error("--credential twice: accepted")
	}
}
