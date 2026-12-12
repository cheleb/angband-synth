// Package userdir is the users, as the cluster's User objects say (plans/phase-8-api-and-web.md, decision 20), kept
// current by a watch: angband-api finds who a login or a token is, angband-controller who put a label on. Only active
// users are found: one who is pending, suspended or deleted is no one here.
package userdir

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// User is an active user.
type User struct {
	ID string // a lowercase UUID, the User's name
	// GitHub is the handle, for people and for a label's author; GitHubID, the account's number, is what a login is
	// matched on (decision 8): a handle can be renamed, then taken by someone else.
	GitHub   string
	GitHubID int64
}

// Dir is the active users.
type Dir struct {
	mu   sync.RWMutex
	byID map[string]User
}

// Static is a directory that never changes but by Set and Remove (tests).
func Static(us ...User) *Dir {
	d := &Dir{byID: map[string]User{}}
	for _, u := range us {
		d.Set(u)
	}
	return d
}

// Set adds or replaces a user.
func (d *Dir) Set(u User) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.byID[u.ID] = u
}

// Remove takes a user out.
func (d *Dir) Remove(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.byID, id)
}

// All are the active users, by id.
func (d *Dir) All() []User {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]User, 0, len(d.byID))
	for _, u := range d.byID {
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b User) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// ByID finds a user by id.
func (d *Dir) ByID(id string) (User, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	u, ok := d.byID[id]
	return u, ok
}

// ByGitHubID finds a user by their GitHub account's number.
func (d *Dir) ByGitHubID(id int64) (User, bool) {
	return d.only(func(u User) bool { return u.GitHubID == id })
}

// ByHandle finds a user by GitHub handle, ignoring case (GitHub's handles are).
func (d *Dir) ByHandle(login string) (User, bool) {
	return d.only(func(u User) bool { return strings.EqualFold(u.GitHub, login) })
}

// only is the one user that matches. Nothing keeps two Users from naming one account (a CRD can't compare objects):
// then it's neither, rather than whichever comes first.
func (d *Dir) only(match func(User) bool) (User, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var found User
	n := 0
	for _, u := range d.byID {
		if match(u) {
			found = u
			n++
		}
	}
	if n != 1 {
		return User{}, false
	}
	return found, true
}

// Watch fills a directory from the cluster's Users and keeps it current until ctx ends. It returns once they have all
// been read. The client needs get, list and watch on them.
func Watch(ctx context.Context, dyn dynamic.Interface, log *slog.Logger) (*Dir, error) {
	d := Static()
	inf := dynamicinformer.NewFilteredDynamicInformer(dyn, v1alpha1.UserResource, metav1.NamespaceAll, 0, cache.Indexers{}, nil).Informer()
	upsert := func(o any) {
		x, ok := o.(*unstructured.Unstructured)
		if !ok {
			return
		}
		var u v1alpha1.User
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(x.Object, &u); err != nil {
			log.Error("a User unreadable: not a user", "user", x.GetName(), "err", err)
			d.Remove(x.GetName())
			return
		}
		_, had := d.ByID(u.Name)
		if u.Spec.State != v1alpha1.UserActive || !u.DeletionTimestamp.IsZero() {
			d.Remove(u.Name)
			if had {
				log.Info("user no longer active", "user", u.Name, "state", u.Spec.State)
			}
			return
		}
		d.Set(User{ID: u.Name, GitHub: u.Spec.GitHub, GitHubID: u.Spec.GitHubID})
		if !had {
			log.Info("user", "user", u.Name, "github", u.Spec.GitHub)
		}
	}
	reg, err := inf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    upsert,
		UpdateFunc: func(_, o any) { upsert(o) },
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if x, ok := o.(*unstructured.Unstructured); ok {
				d.Remove(x.GetName())
				log.Info("user deleted", "user", x.GetName())
			}
		},
	})
	if err != nil {
		return nil, err
	}
	go inf.RunWithContext(ctx)
	wctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if !cache.WaitForCacheSync(wctx.Done(), reg.HasSynced) { // the handler has seen every User, not only the cache
		return nil, fmt.Errorf("the Users can't be read (is the User CRD installed, and may this ServiceAccount list them?): %w", wctx.Err())
	}
	return d, nil
}
