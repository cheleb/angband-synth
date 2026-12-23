package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/trigger"
)

// Repository is a repository the controller watches, with its own triggers.
type Repository struct {
	Owner, Repo string
	Triggers    []trigger.Trigger
}

// KubeRepositories are the cluster's Repository objects that are Ready as they now stand: angband-users has checked
// their triggers and given the controller access. They're read at each poll, so a change is in use at the next one. One
// that can't be read is left out, with an error, and doesn't stop the others.
func KubeRepositories(dyn dynamic.Interface) func(context.Context) ([]Repository, error) {
	return func(ctx context.Context) ([]Repository, error) {
		l, err := dyn.Resource(v1alpha1.RepositoryResource).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("repositories: %w", err)
		}
		var out []Repository
		var errs []error
		for _, x := range l.Items {
			var r v1alpha1.Repository
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(x.Object, &r); err != nil {
				errs = append(errs, fmt.Errorf("repository %s: %w", x.GetName(), err))
				continue
			}
			ready := meta.IsStatusConditionTrue(r.Status.Conditions, "Ready") && r.Status.ObservedGeneration == r.Generation
			if !ready || !r.DeletionTimestamp.IsZero() || len(r.Spec.Triggers) == 0 {
				continue
			}
			owner, repo, err := agent.ParseRepo(r.Spec.Repository)
			if err == nil {
				var ts []trigger.Trigger
				if ts, err = trigger.Of(&r.Spec); err == nil {
					out = append(out, Repository{Owner: owner, Repo: repo, Triggers: ts})
					continue
				}
			}
			errs = append(errs, fmt.Errorf("repository %s: %w", r.Name, err))
		}
		return out, errors.Join(errs...)
	}
}

// logWatched says what is watched, when it changes: the repositories, their triggers, and the polling's GitHub calls an
// hour (one list per trigger), against the installation's 5,000: a warning past half.
func (c *Controller) logWatched(repos []Repository) {
	var names []string
	triggers := 0
	for _, r := range repos {
		var labels []string
		for _, t := range r.Triggers {
			labels = append(labels, t.Label)
			triggers++
		}
		names = append(names, r.Owner+"/"+r.Repo+" ("+strings.Join(labels, ", ")+")")
	}
	if c.watched != nil && slices.Equal(names, c.watched) {
		return
	}
	c.watched = append([]string{}, names...)
	calls := int(time.Hour/c.Cfg.Interval()) * triggers
	c.Log.Info("watching", "repositories", names, "apiCallsPerHour", calls)
	if calls > 2500 {
		c.Log.Warn("polling uses more than half of the installation's API limit (5,000 an hour)", "apiCallsPerHour", calls)
	}
}
