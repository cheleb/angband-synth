package users

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Reconciler renders each User's objects (render.go) and reports in its status.
type Reconciler struct {
	Client client.Client
	Config *Config
}

// The Ready condition's reasons.
const (
	ReasonRendered      = "Rendered"
	ReasonNotActive     = "NotActive"
	ReasonMissingSource = "MissingSource"
	ReasonFailed        = "Failed"
)

func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	var u v1alpha1.User
	if err := r.Client.Get(ctx, req.NamespacedName, &u); err != nil {
		if apierrors.IsNotFound(err) { // deleted, or the list itself changed (SetupWithManager)
			err = r.impersonation(ctx)
		}
		return reconcile.Result{}, err
	}
	// Before anything else: an active user's bindings below are of no use to angband-api without it, and one no longer
	// active leaves the list first.
	if err := r.impersonation(ctx); err != nil {
		return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionFalse, ReasonFailed, "", err)
	}
	if !u.DeletionTimestamp.IsZero() {
		return reconcile.Result{}, nil // the garbage collector takes what it owns; the namespace stays
	}
	if u.Spec.State != v1alpha1.UserActive {
		// Pending: nothing yet. Suspended: no more access, nor personal values; the namespace and its agents stay
		// (their grants then name values angband-authz no longer has).
		err := r.prune(ctx, &u, nil)
		return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionFalse, ReasonNotActive, "the user is "+string(u.Spec.State), err)
	}
	if err := r.apply(ctx, Namespace(&u)); err != nil {
		return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionFalse, ReasonFailed, "", err)
	}
	shared, err := r.shared(ctx)
	if err != nil {
		return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionFalse, ReasonFailed, "", err)
	}
	objs, missing := Render(&u, r.Config, shared)
	for _, o := range objs {
		if err := r.apply(ctx, o); err != nil {
			return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionFalse, ReasonFailed, "", err)
		}
	}
	if err := r.prune(ctx, &u, objs); err != nil {
		return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionFalse, ReasonFailed, "", err)
	}
	if len(missing) > 0 {
		// Not an error to retry: the shared namespace's objects are watched, and their arrival reconciles again.
		return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionFalse, ReasonMissingSource, "not in the shared namespace yet: "+strings.Join(missing, ", "), nil)
	}
	return reconcile.Result{}, r.status(ctx, &u, metav1.ConditionTrue, ReasonRendered, "namespace "+v1alpha1.UserNamespace(u.Name)+" and its bindings in place", nil)
}

// impersonation keeps the ClusterRole of whom angband-api may act as equal to the active users.
func (r *Reconciler) impersonation(ctx context.Context) error {
	if r.Config.API == nil {
		return nil
	}
	var l v1alpha1.UserList
	if err := r.Client.List(ctx, &l); err != nil {
		return err
	}
	return r.apply(ctx, Impersonation(r.Config.API.ClusterRole, l.Items))
}

// apply writes an object with server-side apply, as angband-users, taking over fields another manager held (the
// chart's, for a namespace 7g's chart made). An object another controller owns (trust-manager's bundle, in a
// namespace it wrote to before step 5a) is deleted first: an object has one controller.
func (r *Reconciler) apply(ctx context.Context, o *unstructured.Unstructured) error {
	if len(o.GetOwnerReferences()) > 0 {
		cur := &unstructured.Unstructured{}
		cur.SetGroupVersionKind(o.GroupVersionKind())
		err := r.Client.Get(ctx, client.ObjectKeyFromObject(o), cur)
		if client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("%s %s: %w", o.GetKind(), key(o), err)
		}
		if err == nil {
			if c := metav1.GetControllerOfNoCopy(cur); c != nil && c.UID != o.GetOwnerReferences()[0].UID {
				uid := cur.GetUID()
				if err := r.Client.Delete(ctx, cur, client.Preconditions{UID: &uid}); client.IgnoreNotFound(err) != nil {
					return fmt.Errorf("%s %s, owned by %s %s: %w", o.GetKind(), key(o), c.Kind, c.Name, err)
				}
			}
		}
	}
	return apply(ctx, r.Client, o)
}

func apply(ctx context.Context, c client.Client, o *unstructured.Unstructured) error {
	if err := c.Apply(ctx, client.ApplyConfigurationFromUnstructured(o), client.FieldOwner(Manager), client.ForceOwnership); err != nil {
		return fmt.Errorf("%s %s: %w", o.GetKind(), key(o), err)
	}
	return nil
}

// prune deletes the user's bindings and ExternalSecrets that keep isn't rendering (all of them for a user who isn't
// active; a personal key gone from the catalog).
func (r *Reconciler) prune(ctx context.Context, u *v1alpha1.User, keep []*unstructured.Unstructured) error {
	kept := map[string]bool{}
	for _, o := range keep {
		kept[o.GetKind()+" "+key(o)] = true
	}
	sel := client.MatchingLabels{LabelUser: u.Name, "app.kubernetes.io/managed-by": Manager}
	var rbs rbacv1.RoleBindingList
	if err := r.Client.List(ctx, &rbs, sel); err != nil {
		return err
	}
	var gone []client.Object
	for i := range rbs.Items {
		if !kept["RoleBinding "+rbs.Items[i].Namespace+"/"+rbs.Items[i].Name] {
			gone = append(gone, &rbs.Items[i])
		}
	}
	if r.Config.Personal != nil {
		es := &unstructured.UnstructuredList{}
		es.SetGroupVersionKind(GVKExternalSecret.GroupVersion().WithKind("ExternalSecretList"))
		if err := r.Client.List(ctx, es, sel, client.InNamespace(r.Config.Personal.Namespace)); err != nil {
			return err
		}
		for i := range es.Items {
			if !kept["ExternalSecret "+key(&es.Items[i])] {
				gone = append(gone, &es.Items[i])
			}
		}
	}
	for _, o := range gone {
		if err := r.Client.Delete(ctx, o); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete %s/%s: %w", o.GetNamespace(), o.GetName(), err)
		}
	}
	return nil
}

// shared reads the objects a user's namespace copies from the shared one (a missing one is left out).
func (r *Reconciler) shared(ctx context.Context) (Shared, error) {
	s := Shared{ConfigMaps: map[string]*unstructured.Unstructured{}, NetworkPolicies: map[string]*unstructured.Unstructured{}}
	for _, c := range []struct {
		names []string
		gvk   schema.GroupVersionKind
		into  map[string]*unstructured.Unstructured
	}{{r.Config.Copy.ConfigMaps, GVKConfigMap, s.ConfigMaps}, {r.Config.Copy.NetworkPolicies, GVKNetworkPolicy, s.NetworkPolicies}} {
		for _, n := range c.names {
			o := &unstructured.Unstructured{}
			o.SetGroupVersionKind(c.gvk)
			err := r.Client.Get(ctx, types.NamespacedName{Namespace: r.Config.SharedNamespace, Name: n}, o)
			switch {
			case apierrors.IsNotFound(err):
			case err != nil:
				return s, fmt.Errorf("%s %s/%s: %w", c.gvk.Kind, r.Config.SharedNamespace, n, err)
			default:
				c.into[n] = o
			}
		}
	}
	return s, nil
}

func key(o client.Object) string {
	if o.GetNamespace() == "" {
		return o.GetName()
	}
	return o.GetNamespace() + "/" + o.GetName()
}

// status writes the Ready condition (and the namespace, once it exists), and returns err.
func (r *Reconciler) status(ctx context.Context, u *v1alpha1.User, st metav1.ConditionStatus, reason, msg string, err error) error {
	if err != nil {
		msg = err.Error()
	}
	if st == metav1.ConditionTrue {
		u.Status.Namespace = v1alpha1.UserNamespace(u.Name)
	}
	u.Status.ObservedGeneration = u.Generation
	meta.SetStatusCondition(&u.Status.Conditions, metav1.Condition{Type: "Ready", Status: st, Reason: reason, Message: msg, ObservedGeneration: u.Generation})
	if serr := r.Client.Status().Update(ctx, u); serr != nil && !apierrors.IsConflict(serr) {
		return fmt.Errorf("status: %w (after %v)", serr, err)
	}
	return err
}

// SetupWithManager watches Users, what they own, the shared namespace's copied objects (each change reconciles
// every User), and the users' namespaces (one deleted by hand is made again).
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	all := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		var l v1alpha1.UserList
		if err := mgr.GetClient().List(ctx, &l); err != nil {
			return nil
		}
		out := make([]reconcile.Request, 0, len(l.Items))
		for _, u := range l.Items {
			out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Name: u.Name}})
		}
		return out
	})
	copied := func(names []string) predicate.Predicate {
		return predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetNamespace() == r.Config.SharedNamespace && slices.Contains(names, o.GetName())
		})
	}
	byLabel := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		if id := o.GetLabels()[LabelUser]; id != "" {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: id}}}
		}
		return nil
	})
	b := ctrl.NewControllerManagedBy(mgr).Named(Manager).
		For(&v1alpha1.User{}).
		Owns(&rbacv1.RoleBinding{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Watches(&corev1.ConfigMap{}, all, builder.WithPredicates(copied(r.Config.Copy.ConfigMaps))).
		Watches(&networkingv1.NetworkPolicy{}, all, builder.WithPredicates(copied(r.Config.Copy.NetworkPolicies))).
		Watches(&corev1.Namespace{}, byLabel, builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetLabels()[LabelUser] != ""
		})))
	if r.Config.API != nil {
		// Changed or deleted by hand: a request for no User in particular puts it back (also at the start, with no User).
		b = b.Watches(&rbacv1.ClusterRole{}, handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: r.Config.API.ClusterRole}}}
		}), builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetName() == r.Config.API.ClusterRole })))
	}
	if r.Config.Personal != nil {
		es := &unstructured.Unstructured{}
		es.SetGroupVersionKind(GVKExternalSecret)
		b = b.Owns(es)
	}
	return b.Complete(r)
}

// Selector is the label selector of what angband-users renders, for its cache.
func Selector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"app.kubernetes.io/managed-by": Manager})
}
