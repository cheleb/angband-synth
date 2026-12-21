package users

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/trigger"
)

// RepositoryReconciler gives angband-controller access to the repositories the Repository objects name, and no other
// (plans/phase-8-api-and-web.md, step 7a): its AgentGrant's scope, and the list its admission policy holds its runs'
// grants to. The controller can write neither: what it watches is never its own choice. Each Repository's status says
// whether it's watched, or why not.
//
// Both objects name every repository, so each change reconciles them all.
type RepositoryReconciler struct {
	Client     client.Client
	Namespace  string // the shared agents' namespace
	Controller string // angband-controller's name: its grant's, and what its ConfigMaps' names start with
	Secret     string // its catalog secret (GITHUB_APP_TRIGGERS)
	// Catalog is angband-authz's catalog, read through Reader (not in the cache): when it names its installation's
	// owner, the grant names repositories in full (step 14b). Empty: short names, as before.
	Catalog types.NamespacedName
	Reader  client.Reader
}

// recheck is how soon a catalog change reaches the grant: the catalog isn't watched (it isn't in the cache).
const recheck = 10 * time.Minute

// PolicyConfigMap is the chart's part of the controller's admission policies' parameters; its key profiles are those
// triggers may use.
func (r *RepositoryReconciler) PolicyConfigMap() string { return r.Controller + "-policy" }

// RepositoriesConfigMap is this reconciler's part: its key repos are the watched repositories.
func (r *RepositoryReconciler) RepositoriesConfigMap() string { return r.Controller + "-repositories" }

// LimitsConfigMap is this reconciler's too (step 12b): what the controller's runs may hold, the parameters of its
// admission policies. The chart's PolicyConfigMap, and the secrets and image of each Profile triggers may use: an admin
// who declares one widens the runs' limits, within the providers and the catalog, never to a person's secret (the
// Profiles' own policy).
func (r *RepositoryReconciler) LimitsConfigMap() string { return r.Controller + "-limits" }

type verdict struct {
	status       metav1.ConditionStatus
	reason, text string
	scoped       bool // in the grant: its access decides the status
}

func (r *RepositoryReconciler) Reconcile(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
	var l v1alpha1.RepositoryList
	if err := r.Client.List(ctx, &l); err != nil {
		return reconcile.Result{}, err
	}
	repos := slices.DeleteFunc(l.Items, func(x v1alpha1.Repository) bool { return !x.DeletionTimestamp.IsZero() })
	// The oldest first: they keep their place past MaxRepositories.
	slices.SortFunc(repos, func(a, b v1alpha1.Repository) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})
	agents, policy, profiles, err := r.cluster(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}
	if err := r.limits(ctx, Limits(policy, agents, profiles)); err != nil {
		return reconcile.Result{}, err
	}
	in, err := r.installations(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}
	verdicts, scope := Judge(repos, agents, profiles, in)
	granted, why, err := r.access(ctx, scope)
	if err != nil {
		return reconcile.Result{}, err
	}
	for i := range repos {
		if err := r.status(ctx, &repos[i], verdicts[i], granted, why); err != nil {
			return reconcile.Result{}, err
		}
	}
	if r.Catalog.Name == "" {
		return reconcile.Result{}, nil
	}
	return reconcile.Result{RequeueAfter: recheck}, nil
}

// installations are the owners the catalog and the GitHubInstallation objects name (step 14b); nil without a catalog
// (short names). An error is tried again: a short name could mean another organization's repository.
func (r *RepositoryReconciler) installations(ctx context.Context) (*agent.Installations, error) {
	if r.Catalog.Name == "" {
		return nil, nil
	}
	var cm corev1.ConfigMap
	if err := r.Reader.Get(ctx, r.Catalog, &cm); err != nil {
		return nil, fmt.Errorf("the catalog %s: %w", r.Catalog, err)
	}
	in := &agent.Installations{}
	var err error
	if in.Catalog, err = agent.CatalogOwners(cm.Data["grants.yaml"]); err != nil {
		return nil, err
	}
	var l v1alpha1.GitHubInstallationList
	if err := r.Client.List(ctx, &l); err != nil {
		return nil, fmt.Errorf("the GitHub installations: %w", err)
	}
	names := make([]string, len(l.Items))
	for i := range l.Items {
		names[i] = l.Items[i].Name
	}
	in.Objects = agent.ObjectOwners(names)
	return in, nil
}

// cluster is what triggers are checked against: the agents' profiles, and which of them triggers may use. An error is
// tried again; both ConfigMaps are the chart's, and watched, and so are the Profile objects (format version 5).
func (r *RepositoryReconciler) cluster(ctx context.Context) (*agent.Config, map[string]string, []string, error) {
	var ac, pc corev1.ConfigMap
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: r.Namespace, Name: agent.ConfigMapName}, &ac); err != nil {
		return nil, nil, nil, err
	}
	agents, err := agent.ParseConfig(ac.Data[agent.ConfigKey])
	if err != nil {
		return nil, nil, nil, err
	}
	if agents.Version >= 5 {
		var pl v1alpha1.ProfileList
		if err := r.Client.List(ctx, &pl); err != nil {
			return nil, nil, nil, err
		}
		if agents, err = agents.WithProfiles(pl.Items); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: r.Namespace, Name: r.PolicyConfigMap()}, &pc); err != nil {
		return nil, nil, nil, err
	}
	return agents, pc.Data, agents.TriggerProfiles(split(pc.Data["profiles"])), nil
}

func split(csv string) []string {
	if csv == "" {
		return nil
	}
	return strings.Split(csv, ",")
}

// Limits is what the controller's runs may hold: the chart's policy (its credentials' secrets, its own triggers'
// profiles, the deadline), and the secrets and image of each profile triggers may use.
func Limits(policy map[string]string, agents *agent.Config, profiles []string) map[string]string {
	secrets, images := split(policy["secrets"]), split(policy["images"])
	for _, name := range profiles {
		p, ok := agents.Profiles[name]
		if !ok {
			continue
		}
		secrets = append(secrets, p.Secrets...)
		images = append(images, cmp.Or(p.Image, agents.Image))
	}
	slices.Sort(secrets)
	slices.Sort(images)
	return map[string]string{"secrets": strings.Join(slices.Compact(secrets), ","), "images": strings.Join(slices.Compact(images), ","),
		"profiles": strings.Join(profiles, ","), "deadline": policy["deadline"]}
}

// limits writes the controller's runs' limits.
func (r *RepositoryReconciler) limits(ctx context.Context, data map[string]string) error {
	d := map[string]any{}
	for k, v := range data {
		d[k] = v
	}
	cm := &unstructured.Unstructured{Object: map[string]any{"data": d}}
	cm.SetGroupVersionKind(GVKConfigMap)
	cm.SetNamespace(r.Namespace)
	cm.SetName(r.LimitsConfigMap())
	cm.SetLabels(map[string]string{"app.kubernetes.io/part-of": "angband", "app.kubernetes.io/managed-by": Manager})
	return apply(ctx, r.Client, cm)
}

// Judge checks each Repository, and says which repositories the controller gets access to, sorted: as its grant names
// them (Installations.ScopeName: owner/repo when an installation names the owner, the short name otherwise). A
// repository of an owner no installation names, on a catalog that names its own, is NotInstalled.
func Judge(repos []v1alpha1.Repository, agents *agent.Config, profiles []string, in *agent.Installations) ([]verdict, []string) {
	out := make([]verdict, len(repos))
	var scope []string
	for i := range repos {
		x := &repos[i]
		bad := func(reason string, err error) {
			out[i] = verdict{status: metav1.ConditionFalse, reason: reason, text: err.Error()}
		}
		owner, short, err := agent.ParseRepo(x.Spec.Repository)
		if err != nil {
			bad(v1alpha1.ReasonInvalid, err)
			continue
		}
		repo := in.ScopeName(owner, short)
		ts, err := trigger.Of(&x.Spec)
		if err == nil {
			err = trigger.Check(ts, agents, profiles)
		}
		switch {
		case err != nil:
			bad(v1alpha1.ReasonInvalid, err)
		case len(ts) == 0:
			out[i] = verdict{status: metav1.ConditionTrue, reason: v1alpha1.ReasonNoTriggers, text: "no trigger: not watched"}
		case in.NotInstalled(owner) != nil:
			bad(v1alpha1.ReasonNotInstalled, in.NotInstalled(owner))
		case !slices.Contains(scope, repo) && len(scope) == v1alpha1.MaxRepositories:
			bad(v1alpha1.ReasonTooMany, fmt.Errorf("angband-controller watches at most %d repositories", v1alpha1.MaxRepositories))
		default:
			out[i].scoped = true
			if !slices.Contains(scope, repo) {
				scope = append(scope, repo)
			}
		}
	}
	slices.Sort(scope)
	return out, scope
}

// access writes the controller's grant and its policy's list for these repositories (none: no grant), and says whether
// the grant is accepted: True, False with why, or Unknown while angband-authz hasn't answered for it.
func (r *RepositoryReconciler) access(ctx context.Context, scope []string) (metav1.ConditionStatus, string, error) {
	labels := map[string]string{"app.kubernetes.io/part-of": "angband", "app.kubernetes.io/managed-by": Manager}
	cm := &unstructured.Unstructured{Object: map[string]any{"data": map[string]any{"repos": strings.Join(scope, ",")}}}
	cm.SetGroupVersionKind(GVKConfigMap)
	cm.SetNamespace(r.Namespace)
	cm.SetName(r.RepositoriesConfigMap())
	cm.SetLabels(labels)
	if err := apply(ctx, r.Client, cm); err != nil {
		return "", "", err
	}
	var cur v1alpha1.AgentGrant
	err := r.Client.Get(ctx, types.NamespacedName{Namespace: r.Namespace, Name: r.Controller}, &cur)
	if client.IgnoreNotFound(err) != nil {
		return "", "", err
	}
	missing := apierrors.IsNotFound(err)
	if len(scope) == 0 {
		if missing {
			return metav1.ConditionUnknown, "", nil
		}
		return metav1.ConditionUnknown, "", client.IgnoreNotFound(r.Client.Delete(ctx, &cur))
	}
	// No expiry: it lives with the Repositories.
	want := v1alpha1.AgentGrantSpec{Secrets: []string{r.Secret}, Hosts: []string{"api.github.com"},
		Scopes: map[string]v1alpha1.Scope{r.Secret: {Repositories: scope}}}
	switch {
	case missing:
		// With an apply, whose request names it: the Role allows this one name, and a plain create's doesn't have it.
		spec, err := kruntime.DefaultUnstructuredConverter.ToUnstructured(&want)
		if err != nil {
			return "", "", err
		}
		g := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
		g.SetGroupVersionKind(v1alpha1.GroupVersion.WithKind("AgentGrant"))
		g.SetNamespace(r.Namespace)
		g.SetName(r.Controller)
		g.SetLabels(labels)
		return metav1.ConditionUnknown, "", apply(ctx, r.Client, g)
	case !equality.Semantic.DeepEqual(cur.Spec, want):
		// An update, not an apply: its lists are sets, where an apply would leave what someone else added.
		cur.Spec = want
		return metav1.ConditionUnknown, "", r.Client.Update(ctx, &cur, client.FieldOwner(Manager))
	}
	// angband-authz's answer, for this spec (its arrival reconciles again: the grant is watched).
	c := meta.FindStatusCondition(cur.Status.Conditions, "Accepted")
	if c == nil || c.ObservedGeneration != cur.Generation {
		return metav1.ConditionUnknown, "", nil
	}
	return c.Status, c.Message, nil
}

// status writes a Repository's Ready condition, if it changed. While the grant has no answer yet, a repository that was
// watched stays so: another one's arrival doesn't interrupt it.
func (r *RepositoryReconciler) status(ctx context.Context, x *v1alpha1.Repository, v verdict, granted metav1.ConditionStatus, why string) error {
	if v.scoped {
		switch granted {
		case metav1.ConditionTrue:
			v.status, v.reason, v.text = metav1.ConditionTrue, v1alpha1.ReasonWatched, "angband-controller watches it"
		case metav1.ConditionFalse:
			// The message names the repository at fault, which may be another: one grant holds them all.
			v.status, v.reason, v.text = metav1.ConditionFalse, v1alpha1.ReasonGrantNotAccepted, "angband-controller's grant isn't accepted: "+why
		default:
			c := meta.FindStatusCondition(x.Status.Conditions, "Ready")
			if c != nil && c.Status == metav1.ConditionTrue && c.ObservedGeneration == x.Generation {
				return nil
			}
			v.status, v.reason, v.text = metav1.ConditionFalse, v1alpha1.ReasonWaitingForGrant, "waiting for angband-authz to accept angband-controller's grant"
		}
	}
	changed := meta.SetStatusCondition(&x.Status.Conditions, metav1.Condition{Type: "Ready", Status: v.status, Reason: v.reason,
		Message: v.text, ObservedGeneration: x.Generation})
	if !changed && x.Status.ObservedGeneration == x.Generation {
		return nil
	}
	x.Status.ObservedGeneration = x.Generation
	if err := r.Client.Status().Update(ctx, x); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("repository %s: status: %w", x.Name, err)
	}
	return nil
}

// SetupWithManager watches the Repositories, the two ConfigMaps they're checked against, and what it writes (changed by
// hand, it's put back; the grant's status is angband-authz's answer).
func (r *RepositoryReconciler) SetupWithManager(mgr ctrl.Manager) error {
	all := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: "repositories"}}}
	})
	named := func(names ...string) builder.Predicates {
		return builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetNamespace() == r.Namespace && slices.Contains(names, o.GetName())
		}))
	}
	return ctrl.NewControllerManagedBy(mgr).Named(Manager+"-repositories").
		Watches(&v1alpha1.Repository{}, all).
		Watches(&v1alpha1.Profile{}, all).
		Watches(&v1alpha1.GitHubInstallation{}, all).
		Watches(&corev1.ConfigMap{}, all, named(agent.ConfigMapName, r.PolicyConfigMap(), r.RepositoriesConfigMap(), r.LimitsConfigMap())).
		Watches(&v1alpha1.AgentGrant{}, all, named(r.Controller)).
		Complete(r)
}
