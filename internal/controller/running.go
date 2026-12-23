package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Going are the issues whose run hasn't ended, or whose end isn't on the issue yet, by their Repository's name.
type Going map[string][]int64

// add adds an issue, and returns its repository's.
func (g Going) add(owner, repo string, issue int) []int64 {
	k := v1alpha1.RepositoryName(owner + "/" + repo)
	if !slices.Contains(g[k], int64(issue)) {
		g[k] = append(g[k], int64(issue))
		slices.Sort(g[k])
	}
	return g[k]
}

// Running says which runs are going, where whoever would remove a repository sees them (angband-api).
type Running interface {
	// Set makes every repository say these, and those absent from it none.
	Set(ctx context.Context, all Going) error
	// Add makes one say these, before a run starts: an error if it's gone.
	Add(ctx context.Context, owner, repo string, issues []int64) error
}

// KubeRunning says it in the Repository objects' status.
type KubeRunning struct{ Dyn dynamic.Interface }

func (k KubeRunning) Set(ctx context.Context, all Going) error {
	l, err := k.Dyn.Resource(v1alpha1.RepositoryResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("repositories: %w", err)
	}
	var errs []error
	for _, x := range l.Items {
		now, _, _ := unstructured.NestedSlice(x.Object, "status", "running")
		same := slices.EqualFunc(now, all[x.GetName()], func(a any, b int64) bool { return a == b })
		if same {
			continue
		}
		if err := k.write(ctx, x.GetName(), all[x.GetName()]); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (k KubeRunning) Add(ctx context.Context, owner, repo string, issues []int64) error {
	return k.write(ctx, v1alpha1.RepositoryName(owner+"/"+repo), issues)
}

// write replaces this field only: the rest of the status is angband-users'.
func (k KubeRunning) write(ctx context.Context, name string, issues []int64) error {
	b, err := json.Marshal(map[string]any{"status": map[string]any{"running": issues}}) // nil: null, which removes it
	if err != nil {
		return err
	}
	if _, err = k.Dyn.Resource(v1alpha1.RepositoryResource).Patch(ctx, name, types.MergePatchType, b, metav1.PatchOptions{FieldManager: CreatedBy}, "status"); err != nil {
		return fmt.Errorf("repository %s: its runs: %w", name, err)
	}
	return nil
}
