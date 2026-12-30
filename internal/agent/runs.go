package agent

import (
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// A run (plans/phase-7b-runs.md, brought back by plans/phase-7d-triggers.md): a command run once, in its own pod,
// with its own grant, on a fresh clone. A Job built from the same pod spec as a long-lived agent; its grant is
// created and Accepted first, then owned by the Job, so it goes with it.

const (
	// LabelRun is on a run's Job, pod and grant ("true"): what tells a run from a long-lived agent.
	LabelRun = "angband.io/run"
	// LabelJobName is the label Kubernetes puts on a Job's pods.
	LabelJobName = "batch.kubernetes.io/job-name"
	// ExitWrapper is the exit code of the run's wrapper when it fails before the command starts: an image without a
	// supported contract, or a failed clone. Its reason is the pod's termination message, which starts with
	// "angband: ", so a command that exits 125 itself is never mistaken for the wrapper.
	ExitWrapper = 125
	// GrantMargin is how long a run's grant outlives its deadline.
	GrantMargin = 5 * time.Minute
	// runNameBase is the longest name a run's name starts with: <base>-<5 characters> stays a valid agent name.
	runNameBase = 44
)

// argoMarkers are what makes ArgoCD own an object (phase 7, decision 7): never on a run or an agent.
var argoMarkers = []string{"argocd.argoproj.io/tracking-id", "app.kubernetes.io/instance"}

// RunSpec is one run.
type RunSpec struct {
	Spec           // Name is the run's name (RunName), ExpiresAt its grant's expiry
	Deadline       time.Duration
	TTL            time.Duration // how long the finished Job stays
	Command        []string
	Labels         map[string]string // extra labels (the controller's), on the Job, its pod and its grant
	Annotations    map[string]string // extra annotations (the controller's), on the Job
	ContractValues []int             // the contract versions the wrapper accepts (default ContractVersions)
}

// RunName is a new run's name: base (an agent's name, cut to fit), a dash and 5 random characters.
func RunName(base string) (string, error) {
	base = strings.TrimRight(base[:min(len(base), runNameBase)], "-")
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	n := base + "-" + string(b)
	if err := CheckName(n); err != nil {
		return "", fmt.Errorf("run name from %q: %w", base, err)
	}
	return n, nil
}

func (r RunSpec) check(c *Config) (Profile, error) {
	p, err := r.Spec.check(c)
	if err != nil {
		return Profile{}, err
	}
	if r.Deadline <= 0 || r.TTL <= 0 {
		return Profile{}, fmt.Errorf("run %s: a deadline and a time to live are required", r.Name)
	}
	if len(r.Command) == 0 || r.Command[0] == "" {
		return Profile{}, fmt.Errorf("run %s: no command", r.Name)
	}
	for k := range r.Labels {
		if k == LabelAgent || k == LabelRun || k == "app" || k == LabelJobName {
			return Profile{}, fmt.Errorf("run %s: label %s is Angband's", r.Name, k)
		}
		for _, m := range argoMarkers {
			if k == m {
				return Profile{}, fmt.Errorf("run %s: label %s would make ArgoCD own the run", r.Name, k)
			}
		}
	}
	for k := range r.Annotations {
		if k == AnnotationRepo || k == AnnotationHarness || slices.Contains(argoMarkers, k) {
			return Profile{}, fmt.Errorf("run %s: annotation %s is not the caller's", r.Name, k)
		}
	}
	return p, nil
}

// runLabels are a run's labels: an agent's, LabelRun, and the caller's.
func (r RunSpec) runLabels() map[string]string {
	l := Labels(r.Name)
	maps.Copy(l, r.Labels)
	l[LabelRun] = "true"
	return l
}

// RunGrant is the run's AgentGrant: the profile's, as for an agent, with the run's labels.
func RunGrant(c *Config, r RunSpec) (*v1alpha1.AgentGrant, error) {
	if _, err := r.check(c); err != nil {
		return nil, err
	}
	g, err := Grant(c, r.Spec)
	if err != nil {
		return nil, err
	}
	g.Labels = r.runLabels()
	return g, nil
}

// wrapper runs before the command, in the run's container: the contract, then the clone, then exec. Its arguments,
// never script text: $0 the contract file, $1 the supported versions, $2 the clone URL, $3 the directory, $4 the
// harnesses' directory, $5 the profile's harness, then the command. (An init container can't clone: angband-authz maps Running pods only.)
//
// A new pod's network may not be ready at its first instant (OrbStack refused a run's first connection "after 0 ms",
// in 7d's step 7), and Kubernetes has no portable signal for it. So the wrapper waits for the network, not for a
// guess: a clone that fails on the connection itself (git's "Failed to connect", "Could not resolve host", …) is
// tried again each second, for up to ANGBAND_NETWORK_WAIT seconds (30); any other failure (a missing repository, a
// refused token) is reported at once, with git's own first line.
const wrapper = `fail() { echo "angband: $*" >&2; printf 'angband: %s' "$*" 2>/dev/null >/dev/termination-log; exit 125; }
v=$(head -n 1 "$0" 2>/dev/null | tr -d ' \r')
case " $1 " in *" $v "*) ;; *) fail "the image's agent image contract (${v:-none}, $0) is not one this run supports ($1)" ;; esac
if [ "$v" -ge 2 ] && ! { [ -f "$4/$5" ] && [ -x "$4/$5" ]; }; then
  has=
  for f in "$4"/*; do if [ -f "$f" ] && [ -x "$f" ]; then has="$has${has:+, }${f##*/}"; fi; done
  fail "the image has ${has:-no harness}, not $5"
fi
mkdir -p "$HOME" || fail "no HOME ($HOME)"
net='failed to connect|could not connect|couldn.t connect|connection refused|could not resolve host|connection timed out'
w=${ANGBAND_NETWORK_WAIT:-30}; t=0; e=/tmp/angband-clone.err
until git clone -q "$2" "` + WorkspaceDir + `/$3" 2>"$e"; do
  rm -rf "` + WorkspaceDir + `/$3"
  if grep -q -i -E "$net" "$e"; then
    [ $t -lt $w ] && { sleep 1; t=$((t+1)); continue; }
    cat "$e" >&2; fail "clone $2 failed: the network wasn't ready after ${w}s"
  fi
  cat "$e" >&2; fail "clone $2 failed: $(head -n 1 "$e")"
done
[ $t -gt 0 ] && echo "angband: the network was ready after ${t}s" >&2
cd "` + WorkspaceDir + `/$3" || fail "no clone"
shift 5
exec "$@"`

// Job is the run: one pod, never restarted, killed at its deadline, deleted TTL after it finishes. Its workspace is
// an emptyDir of the profile's workspace size.
func Job(c *Config, r RunSpec) (*batchv1.Job, error) {
	p, err := r.check(c)
	if err != nil {
		return nil, err
	}
	size, err := workspaceSize(c, p)
	if err != nil {
		return nil, err
	}
	versions := r.ContractValues
	if versions == nil {
		versions = ContractVersions
	}
	vs := make([]string, len(versions))
	for i, v := range versions {
		vs[i] = strconv.Itoa(v)
	}
	command := append([]string{"sh", "-c", wrapper, ContractFile, strings.Join(vs, " "), CloneURL(c, r.Spec), r.Repo,
		HarnessDir, p.harnessName()}, r.Command...)
	pod := podSpec(c, p, r.Spec, command)
	pod.RestartPolicy = corev1.RestartPolicyNever
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: "workspace",
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &size}}})
	labels := r.runLabels()
	annotations := map[string]string{}
	maps.Copy(annotations, r.Annotations)
	annotations[AnnotationRepo] = r.Owner + "/" + r.Repo
	annotations[AnnotationHarness] = p.harnessName()
	return &batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{Name: r.Name, Namespace: r.Namespace, Labels: labels,
			Annotations: annotations},
		Spec: batchv1.JobSpec{
			BackoffLimit:            ptr.To[int32](0),
			ActiveDeadlineSeconds:   ptr.To(int64(r.Deadline / time.Second)),
			TTLSecondsAfterFinished: ptr.To(int32(r.TTL / time.Second)),
			Template:                corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: pod},
		},
	}, nil
}
