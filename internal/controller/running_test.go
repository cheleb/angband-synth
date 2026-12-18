package controller

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// saidRunning is what the repositories say; with gone, theirs is.
type saidRunning struct {
	now  Going
	gone bool
	runs *fakeRuns
	late bool // a run was there before it was said
}

func (s *saidRunning) Set(_ context.Context, all Going) error {
	s.now = Going{}
	for k, v := range all {
		s.now[k] = slices.Clone(v)
	}
	return nil
}

func (s *saidRunning) Add(_ context.Context, owner, repo string, issues []int64) error {
	if s.gone {
		return errors.New("not found")
	}
	s.late = s.late || len(s.runs.runs) >= len(issues)
	s.now[v1alpha1.RepositoryName(owner+"/"+repo)] = slices.Clone(issues)
	return nil
}

// A repository says its runs from before they start until their end is on the issue.
func TestRunning(t *testing.T) {
	w := newWorld(t, 2)
	said := &saidRunning{runs: w.runs}
	w.c.Running = said
	name := v1alpha1.RepositoryName(owner + "/" + repo)
	says := func(when string, want ...int64) {
		t.Helper()
		if !slices.Equal(said.now[name], want) {
			t.Errorf("%s: %v, want %v", when, said.now, want)
		}
	}
	a, b := w.issue("a", ""), w.issue("b", "")
	w.label("ghp_owner", a, "angband:implement")
	w.label("ghp_owner", b, "angband:implement")
	w.poll()
	says("started", int64(a), int64(b))
	if said.late {
		t.Error("a run started before the repository said so")
	}
	w.runs.end(w.runs.runs[0].Name, true, 0)
	// Ended, and GitHub refuses: its end isn't on the issue.
	token := w.c.GitHub.Token
	w.c.GitHub.Token = "nobody"
	if err := w.c.Poll(context.Background()); err == nil {
		t.Fatal("GitHub refused, and the poll says nothing")
	}
	says("ended, not reported", int64(a), int64(b))
	w.c.GitHub.Token = token
	w.poll()
	says("one reported", int64(w.runs.runs[1].Issue))
	w.runs.end(w.runs.runs[1].Name, false, 1)
	w.poll()
	says("both reported")
}

// A repository removed a moment ago: nothing starts, and the label stays.
func TestRunningGone(t *testing.T) {
	w := newWorld(t, 2)
	w.c.Running = &saidRunning{runs: w.runs, gone: true}
	n := w.issue("a", "")
	w.label("ghp_owner", n, "angband:implement")
	if err := w.c.Poll(context.Background()); err == nil {
		t.Error("no error")
	}
	if len(w.runs.started) != 0 || !slices.Equal(w.labels(n), []string{"angband:implement"}) || len(w.comments(n)) != 0 {
		t.Errorf("%d runs, labels %v, comments %q", len(w.runs.started), w.labels(n), w.comments(n))
	}
}

func TestKubeRunning(t *testing.T) {
	object := func(name string, running ...any) *unstructured.Unstructured {
		st := map[string]any{"observedGeneration": int64(1)}
		if len(running) > 0 {
			st["running"] = running
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "Repository",
			"metadata": map[string]any{"name": name}, "status": st}}
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{v1alpha1.RepositoryResource: "RepositoryList"},
		object("o.same", int64(3)), object("o.over", int64(4)), object("o.new"), object("o.idle"))
	k := KubeRunning{Dyn: dyn}
	ctx := context.Background()
	if err := k.Set(ctx, Going{"o.same": {3}, "o.new": {5}, "o.removed": {6}}); err != nil {
		t.Fatal(err)
	}
	patched := 0
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "patch" {
			patched++
			if a.GetSubresource() != "status" {
				t.Errorf("%+v", a)
			}
		}
	}
	if patched != 2 {
		t.Errorf("%d written, want the two that changed", patched)
	}
	if err := k.Add(ctx, "O", "idle", []int64{7}); err != nil {
		t.Fatal(err)
	}
	if err := k.Add(ctx, "O", "removed", []int64{6}); err == nil {
		t.Error("said on a repository that is gone")
	}
	for name, want := range map[string][]any{"o.same": {int64(3)}, "o.over": nil, "o.new": {int64(5)}, "o.idle": {int64(7)}} {
		o, err := dyn.Resource(v1alpha1.RepositoryResource).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		st := o.Object["status"].(map[string]any)
		if got, _ := st["running"].([]any); !reflect.DeepEqual(got, want) || st["observedGeneration"] != int64(1) {
			t.Errorf("%s: %v, want %v", name, st, want)
		}
	}
}
