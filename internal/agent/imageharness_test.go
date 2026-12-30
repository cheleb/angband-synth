package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// entry writes a harness's entry in dir: a program that prints its name.
func entry(t *testing.T, dir, name string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho \"entry "+name+"\"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func sh(t *testing.T, script string, args ...string) (int, string) {
	t.Helper()
	out, err := exec.Command("sh", append([]string{"-c", script}, args...)...).CombinedOutput()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), string(out)
	} else if err != nil {
		t.Fatal(err)
	}
	return 0, string(out)
}

// An image's harnesses are its entries that are programs, links included, and nothing else in the directory.
func TestListHarnesses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harnesses")
	if code, out := sh(t, listHarnesses, dir); code != 0 || out != "" {
		t.Errorf("no directory: exit %d, %q", code, out)
	}
	entry(t, dir, "claude", 0o755)
	entry(t, dir, "notes", 0o644)
	if err := os.Mkdir(filepath.Join(dir, "directory"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"antigravity": filepath.Join(dir, "claude"), "broken": filepath.Join(dir, "nowhere")} {
		if err := os.Symlink(to, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if code, out := sh(t, listHarnesses, dir); code != 0 || out != "antigravity\nclaude\n" {
		t.Errorf("exit %d, %q", code, out)
	}
}

func TestHarnessResult(t *testing.T) {
	for _, c := range []struct {
		has  []string
		want string
		r    Result
	}{
		{[]string{"claude"}, "claude", Result{"harness", true, "claude"}},
		{[]string{"antigravity", "claude"}, "claude", Result{"harness", true, "claude"}},
		{[]string{"claude"}, "antigravity", Result{"harness", false, "has claude, not antigravity"}},
		{nil, "claude", Result{"harness", false, "has no harness, not claude"}},
	} {
		if r := harnessResult(c.has, c.want); r != c.r {
			t.Errorf("%v, %s: %+v", c.has, c.want, r)
		}
	}
}

// Opening runs the harness's entry; without one (version 1 of the contract), a program of its name; else it says why.
func TestOpenHarness(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harnesses")
	entry(t, dir, "true", 0o755) // the entry wins over the program of that name
	if code, out := sh(t, openHarness, dir, "true"); code != 0 || out != "entry true\n" {
		t.Errorf("its entry: exit %d, %q", code, out)
	}
	if code, out := sh(t, openHarness, filepath.Join(dir, "none"), "true"); code != 0 || out != "" {
		t.Errorf("a program of its name: exit %d, %q", code, out)
	}
	if code, out := sh(t, openHarness, dir, "angband-no-such-program"); code != 127 || !strings.Contains(out, "doesn't say how to start angband-no-such-program") {
		t.Errorf("neither: exit %d, %q", code, out)
	}
}

// An agent from before the record: nothing is guessed, and nothing is checked.
func TestNoRecordedHarness(t *testing.T) {
	c := &Client{Namespace: "ns", KC: fake.NewClientset(&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "agent-old", Namespace: "ns",
		Annotations: map[string]string{AnnotationRepo: "o/r"}}})}
	_, err := c.Exec(t.Context(), "old", ExecOptions{Harness: true})
	if r, ok := RefusalOf(err); !ok || r.Kind != Refused || !strings.Contains(err.Error(), "before Angband recorded harnesses") {
		t.Errorf("opened: %v", err)
	}
	for _, version := range []int{1, 2} {
		if _, ok, err := c.checkHarness(t.Context(), "old", version); ok || err != nil {
			t.Errorf("version %d: checked %v, %v", version, ok, err)
		}
	}
}
