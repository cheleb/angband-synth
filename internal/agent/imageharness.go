package agent

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// An image says which harnesses it has (plans/agent-harness.md, version 2 of the image contract): one entry each in
// HarnessDir, the harness's name, linked to its program. The profile says which one is wanted; what passed the check is
// written on the agent, and opening it runs that entry: no program's name is known here.
const (
	// HarnessDir is where the image's entries are.
	HarnessDir = "/usr/share/angband/harnesses"
	// AnnotationHarness records the harness on the agent's StatefulSet and on a run's Job. None on those from before it.
	AnnotationHarness = "angband.io/harness"
	// harnessContract is the first contract version whose images name their harnesses.
	harnessContract = 2
)

// listHarnesses prints the entries of the directory $0 that are programs, one a line.
const listHarnesses = `for f in "$0"/*; do if [ -f "$f" ] && [ -x "$f" ]; then echo "${f##*/}"; fi; done`

// openHarness runs the harness $1 by its entry in the directory $0. An image of version 1 has none: a program of the
// harness's name is tried (claude's is), and otherwise it says what to do.
const openHarness = `if [ -f "$0/$1" ] && [ -x "$0/$1" ]; then exec "$0/$1"; fi
if command -v "$1" >/dev/null 2>&1; then exec "$1"; fi
echo "angband: this agent's image doesn't say how to start $1: build it again (docs/guide/10-agent-images.md) and start the agent again, or start its program by name in a shell" >&2
exit 127`

// harnessName is the harness a resolved profile runs.
func (p Profile) harnessName() string { return cmp.Or(p.Harness, DefaultHarness) }

// NoHarness is the refusal to open the harness of an agent from before the record.
func NoHarness(name string) error {
	return refuse(Refused, "agent %s started before Angband recorded harnesses: start it again, or run its program with `angband exec %s -- <program>`", name, name)
}

// harnessResult judges an image's harnesses against the wanted one.
func harnessResult(has []string, want string) Result {
	r := Result{Rule: "harness", OK: slices.Contains(has, want), Detail: want}
	if !r.OK {
		r.Detail = fmt.Sprintf("has %s, not %s", cmp.Or(strings.Join(has, ", "), "no harness"), want)
	}
	return r
}

// checkHarness checks the agent's image has the harness recorded on it. ok is false when there is nothing to check: an
// image of version 1 doesn't say, and an agent from before the record has none.
func (c *Client) checkHarness(ctx context.Context, name string, version int) (r Result, ok bool, err error) {
	if version < harnessContract {
		return r, false, nil
	}
	set, err := c.KC.AppsV1().StatefulSets(c.Namespace).Get(ctx, StatefulSetName(name), metav1.GetOptions{})
	if err != nil {
		return r, false, fmt.Errorf("agent %s: %w", name, err)
	}
	want := set.Annotations[AnnotationHarness]
	if want == "" {
		return r, false, nil
	}
	var out, errb strings.Builder
	code, err := c.Exec(ctx, name, ExecOptions{Command: []string{"sh", "-c", listHarnesses, HarnessDir}, NoWorkdir: true, Stdout: &out, Stderr: &errb})
	if err != nil {
		return r, false, err
	}
	if code != 0 {
		return r, false, fmt.Errorf("agent %s: its image's harnesses: exit %d: %s", name, code, trunc(strings.TrimSpace(errb.String()), 300))
	}
	return harnessResult(strings.Fields(out.String()), want), true, nil
}
