// Package users is angband-users (plans/phase-8-api-and-web.md, step 5): from each active User, its namespace and
// what goes in it, its personal ExternalSecrets, and its name in the list of whom angband-api may impersonate. From the
// Repositories (step 7), angband-controller's access to them (repositories.go).
//
// It creates no Role: the rules are ClusterRoles the chart defines, bound per namespace (bind on those names only).
// What the shared agents' namespace holds and a user's must hold too (the agents' defaults, the CA bundle, the
// NetworkPolicies) is copied from there, so the chart stays its only source.
package users

import (
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// Manager is the field manager of every write, and the managed-by label of what it renders.
const Manager = "angband-users"

// LabelUser marks an object as following from the User with this id (and the namespace as theirs: angband-authz,
// the controller's policies and the API read it). Only a cluster admin, or angband-users, sets it.
const LabelUser = "angband.io/user"

// Config is angband-users' configuration (the chart's ConfigMap angband-users).
type Config struct {
	// The shared agents' namespace, whose ConfigMaps and NetworkPolicies are copied.
	SharedNamespace string `json:"sharedNamespace"`
	// The egress namespace: the gateway's Role binding.
	EgressNamespace string `json:"egressNamespace"`
	Copy            struct {
		ConfigMaps      []string `json:"configMaps"`
		NetworkPolicies []string `json:"networkPolicies"`
	} `json:"copy"`
	// ClusterRoles bound to the user in their namespace: the agents and runs, their preferences.
	Roles struct {
		Agents      string `json:"agents"`
		Preferences string `json:"preferences"`
	} `json:"roles"`
	// The Role in the egress namespace bound to the user: the gateway Service's address, for up the kubeconfig's way.
	GatewayRole string `json:"gatewayRole"`
	// angband-controller, when a trigger runs as its labeller (7g decision 12): its ClusterRole, bound to its
	// ServiceAccount in each user's namespace. Absent otherwise.
	Controller *struct {
		ServiceAccount string `json:"serviceAccount"`
		Namespace      string `json:"namespace"`
		ClusterRole    string `json:"clusterRole"`
	} `json:"controller,omitempty"`
	// angband-api, when it's on: the ClusterRole, bound to it by the chart, that says whom it may impersonate (phase 8,
	// decision 9): the active users, by name. angband-users owns its rules.
	API *struct {
		ClusterRole string `json:"clusterRole"`
	} `json:"api,omitempty"`
	// The personal secrets (7g decision 5): one ExternalSecret per user and key, in their own namespace, which
	// angband-authz watches (phase 8, step 5b). Absent without a store.
	Personal *struct {
		Namespace       string   `json:"namespace"`
		Keys            []string `json:"keys"`
		Env             string   `json:"env"`
		Store           string   `json:"store"`
		RefreshInterval string   `json:"refreshInterval"`
	} `json:"personal,omitempty"`
}

// ParseConfig reads and checks the configuration.
func ParseConfig(data []byte) (*Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return nil, fmt.Errorf("angband-users' configuration: %w", err)
	}
	for name, v := range map[string]string{"sharedNamespace": c.SharedNamespace, "egressNamespace": c.EgressNamespace,
		"roles.agents": c.Roles.Agents, "roles.preferences": c.Roles.Preferences, "gatewayRole": c.GatewayRole} {
		if v == "" {
			return nil, fmt.Errorf("angband-users' configuration: %s is required", name)
		}
	}
	if c.Controller != nil && (c.Controller.ServiceAccount == "" || c.Controller.Namespace == "" || c.Controller.ClusterRole == "") {
		return nil, fmt.Errorf("angband-users' configuration: controller needs serviceAccount, namespace and clusterRole")
	}
	if c.API != nil && c.API.ClusterRole == "" {
		return nil, fmt.Errorf("angband-users' configuration: api needs clusterRole")
	}
	if c.Personal != nil && (c.Personal.Namespace == "" || c.Personal.Env == "" || c.Personal.Store == "" || c.Personal.RefreshInterval == "") {
		return nil, fmt.Errorf("angband-users' configuration: personal needs namespace, env, store and refreshInterval")
	}
	return &c, nil
}

var (
	GVKNamespace      = schema.GroupVersionKind{Version: "v1", Kind: "Namespace"}
	GVKConfigMap      = schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}
	GVKNetworkPolicy  = schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy"}
	GVKClusterRole    = schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"}
	GVKRoleBinding    = schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "RoleBinding"}
	GVKExternalSecret = schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "ExternalSecret"}
)

// Subjects are who the user's bindings name: the name angband-api acts as for them (decision 20), and their own
// Kubernetes subject if they have one, for kubectl.
func Subjects(u *v1alpha1.User) []any {
	out := []any{map[string]any{"kind": "User", "apiGroup": "rbac.authorization.k8s.io", "name": v1alpha1.UserIdentity(u.Name)}}
	switch k := u.Spec.Kube; {
	case k != nil && k.User != "":
		out = append(out, map[string]any{"kind": "User", "apiGroup": "rbac.authorization.k8s.io", "name": k.User})
	case k != nil && k.Group != "":
		out = append(out, map[string]any{"kind": "Group", "apiGroup": "rbac.authorization.k8s.io", "name": k.Group})
	}
	return out
}

// Impersonation is the ClusterRole that lets angband-api act as the active users: their names and no others. With no
// user it has no rule: a rule without resourceNames would allow everyone.
func Impersonation(name string, us []v1alpha1.User) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{}}
	o.SetGroupVersionKind(GVKClusterRole)
	o.SetName(name)
	o.SetLabels(map[string]string{"app.kubernetes.io/part-of": "angband", "app.kubernetes.io/managed-by": Manager})
	names := []string{}
	for _, u := range us {
		if u.Spec.State == v1alpha1.UserActive && u.DeletionTimestamp.IsZero() {
			names = append(names, v1alpha1.UserIdentity(u.Name))
		}
	}
	slices.Sort(names)
	rules := []any{}
	if len(names) > 0 {
		l := make([]any, len(names))
		for i, n := range names {
			l[i] = n
		}
		rules = append(rules, map[string]any{"apiGroups": []any{""}, "resources": []any{"users"}, "verbs": []any{"impersonate"}, "resourceNames": l})
	}
	o.Object["rules"] = rules
	return o
}

// Shared is what the shared namespace holds that a user's copies: the ConfigMaps and NetworkPolicies Config.Copy
// names, as read (a missing one is absent).
type Shared struct {
	ConfigMaps      map[string]*unstructured.Unstructured
	NetworkPolicies map[string]*unstructured.Unstructured
}

// Namespace is the user's namespace: Pod Security restricted, outside the mesh, labelled for angband-authz
// (angband.io/agents) and as the user's. No owner: deleting the User keeps it.
func Namespace(u *v1alpha1.User) *unstructured.Unstructured {
	return obj(GVKNamespace, "", v1alpha1.UserNamespace(u.Name), map[string]string{
		"pod-security.kubernetes.io/enforce":         "restricted",
		"pod-security.kubernetes.io/enforce-version": "latest",
		"istio-injection":                            "disabled",
		"angband.io/agents":                          "true",
	}, u, nil)
}

// Render is what follows from an active User besides its namespace, each object owned by the User. A copy whose
// source is missing is left out (Missing names it).
func Render(u *v1alpha1.User, c *Config, s Shared) (out []*unstructured.Unstructured, missing []string) {
	ns := v1alpha1.UserNamespace(u.Name)
	own := ownerRef(u)
	for _, name := range c.Copy.ConfigMaps {
		src := s.ConfigMaps[name]
		if src == nil {
			missing = append(missing, "ConfigMap "+c.SharedNamespace+"/"+name)
			continue
		}
		o := obj(GVKConfigMap, ns, name, nil, u, own)
		for _, f := range []string{"data", "binaryData"} {
			if v, ok := src.Object[f]; ok {
				o.Object[f] = v
			}
		}
		out = append(out, o)
	}
	for _, name := range c.Copy.NetworkPolicies {
		src := s.NetworkPolicies[name]
		if src == nil {
			missing = append(missing, "NetworkPolicy "+c.SharedNamespace+"/"+name)
			continue
		}
		o := obj(GVKNetworkPolicy, ns, name, nil, u, own)
		o.Object["spec"] = src.Object["spec"]
		out = append(out, o)
	}
	out = append(out, Bindings(u, c)...)
	out = append(out, ExternalSecrets(u, c)...)
	return out, missing
}

// Bindings are the user's RoleBindings (and the controller's, in their namespace): what an active user may do, and
// what a suspended or pending one loses.
func Bindings(u *v1alpha1.User, c *Config) []*unstructured.Unstructured {
	ns := v1alpha1.UserNamespace(u.Name)
	own := ownerRef(u)
	sub := Subjects(u)
	out := []*unstructured.Unstructured{
		binding(u, own, ns, c.Roles.Agents, "ClusterRole", c.Roles.Agents, sub),
		binding(u, own, ns, c.Roles.Preferences, "ClusterRole", c.Roles.Preferences, sub),
		binding(u, own, c.EgressNamespace, c.GatewayRole+"-"+u.Name, "Role", c.GatewayRole, sub),
	}
	if ctl := c.Controller; ctl != nil {
		out = append(out, binding(u, own, ns, ctl.ClusterRole, "ClusterRole", ctl.ClusterRole,
			[]any{map[string]any{"kind": "ServiceAccount", "name": ctl.ServiceAccount, "namespace": ctl.Namespace}}))
	}
	return out
}

// ExternalSecrets are the user's personal values, one per key, in the personal secrets' namespace, where no pod runs
// (someone who may create pods in their own namespace could mount a Secret there). Deleted with the value: a user gone, or a value they deleted,
// is gone from angband-authz too.
func ExternalSecrets(u *v1alpha1.User, c *Config) []*unstructured.Unstructured {
	p := c.Personal
	if p == nil {
		return nil
	}
	var out []*unstructured.Unstructured
	for _, k := range slices.Sorted(slices.Values(p.Keys)) {
		name := v1alpha1.UserSecretName(u.Name, k)
		o := obj(GVKExternalSecret, p.Namespace, name, nil, u, ownerRef(u))
		o.Object["spec"] = map[string]any{
			"refreshInterval": p.RefreshInterval,
			"secretStoreRef":  map[string]any{"kind": "SecretStore", "name": p.Store},
			"target":          map[string]any{"name": name, "creationPolicy": "Owner", "deletionPolicy": "Delete"},
			"data": []any{map[string]any{"secretKey": k,
				"remoteRef": map[string]any{"key": p.Env + "/users/" + u.Name + "/" + k, "property": "value"}}},
		}
		out = append(out, o)
	}
	return out
}

func binding(u *v1alpha1.User, own map[string]any, ns, name, kind, role string, subjects []any) *unstructured.Unstructured {
	o := obj(GVKRoleBinding, ns, name, nil, u, own)
	o.Object["roleRef"] = map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": kind, "name": role}
	o.Object["subjects"] = subjects
	return o
}

// obj is an object with angband-users' labels (never the chart's: ArgoCD and Helm would take it for theirs).
func obj(gvk schema.GroupVersionKind, ns, name string, labels map[string]string, u *v1alpha1.User, own map[string]any) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{}}
	o.SetGroupVersionKind(gvk)
	o.SetName(name)
	if ns != "" {
		o.SetNamespace(ns)
	}
	l := map[string]string{"app.kubernetes.io/part-of": "angband", "app.kubernetes.io/managed-by": Manager, LabelUser: u.Name}
	maps.Copy(l, labels)
	o.SetLabels(l)
	if own != nil {
		o.Object["metadata"].(map[string]any)["ownerReferences"] = []any{own}
	}
	return o
}

// ownerRef makes the User the object's owner: deleting the User deletes it. Not blockOwnerDeletion (that would need
// the right to set finalizers on Users).
func ownerRef(u *v1alpha1.User) map[string]any {
	return map[string]any{"apiVersion": v1alpha1.GroupVersion.String(), "kind": "User", "name": u.Name, "uid": string(u.UID), "controller": true}
}
