package chart

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/users"
)

// TestUsersParity (plans/phase-8-api-and-web.md, step 5a): what angband-users renders from the chart's Users matches
// what 7g's chart rendered per user (testdata/users-7g.yaml, the same values). Not object for object (Roles became
// ClusterRoles bound per namespace, and the names of the bindings changed), but in effect:
//   - each subject holds the same rules in each namespace;
//   - the namespace has the same labels, the same NetworkPolicies and the same agents' defaults;
//   - the personal ExternalSecrets are the same, but for their namespace (step 5b).
//
// Since step 13b a user no longer writes their grants (angband-api does).
//
// Since step 15b the federated choice is marked byGrant (in the fixture too): only with an admin's grant.
// Since step 15d the default is a person's subscription, personal (in the fixture too).
//
// Since step 5b each user also has a second subject, the name angband-api acts as: it holds exactly what theirs does.
func TestUsersParity(t *testing.T) {
	old := readFixture(t, "testdata/users-7g.yaml")
	objs := renderRaw(t, e2eValues, "-f", usersValues(t), "--set", "cluster.apiServer.ip=10.0.0.1")

	// angband-users' configuration, the shared namespace's objects it copies, and the Users, as the chart renders them.
	var cfg *users.Config
	sh := users.Shared{ConfigMaps: map[string]*unstructured.Unstructured{}, NetworkPolicies: map[string]*unstructured.Unstructured{}}
	var us []*v1alpha1.User
	clusterRoles := map[string][]any{}
	for _, o := range objs {
		ns, _ := dig(o, "metadata", "namespace").(string)
		name, _ := dig(o, "metadata", "name").(string)
		switch {
		case o["kind"] == "ConfigMap" && ns == "angband-egress" && name == "angband-users":
			c, err := users.ParseConfig([]byte(dig(o, "data", "config.yaml").(string)))
			if err != nil {
				t.Fatal(err)
			}
			cfg = c
		case o["kind"] == "ConfigMap" && ns == "angband-agents":
			sh.ConfigMaps[name] = &unstructured.Unstructured{Object: o}
		case o["kind"] == "NetworkPolicy" && ns == "angband-agents":
			sh.NetworkPolicies[name] = &unstructured.Unstructured{Object: o}
		case o["kind"] == "User":
			var u v1alpha1.User
			b, _ := json.Marshal(o)
			if err := json.Unmarshal(b, &u); err != nil {
				t.Fatal(err)
			}
			us = append(us, &u)
		case o["kind"] == "ClusterRole":
			clusterRoles[name], _ = dig(o, "rules").([]any)
		}
		if strings.HasPrefix(ns, "angband-u-") || o["kind"] == "Namespace" && strings.HasPrefix(name, "angband-u-") {
			t.Errorf("the chart still renders %s %s/%s: angband-users' now", o["kind"], ns, name)
		}
	}
	if cfg == nil || len(us) != 2 {
		t.Fatalf("config %v, %d Users", cfg, len(us))
	}
	// trust-manager's bundle is no chart object: a stand-in, so that the render is complete.
	sh.ConfigMaps["angband-ca"] = &unstructured.Unstructured{Object: map[string]any{"data": map[string]any{"ca.crt": "PEM"}}}

	var now []map[string]any
	for _, u := range us {
		if u.Spec.State != "" {
			t.Errorf("%s: state %s, want none", u.Name, u.Spec.State)
		}
		u.Spec.State = v1alpha1.UserActive // the CRD's default
		r, missing := users.Render(u, cfg, sh)
		if len(missing) > 0 {
			t.Fatalf("missing %v", missing)
		}
		now = append(now, users.Namespace(u).Object)
		for _, o := range r {
			now = append(now, o.Object)
		}
	}
	// The ClusterRoles the new bindings name, and the Role in the egress namespace both name, resolved alike.
	oldRoles, newRoles := roleRules(old), roleRules(nil)
	for n, rules := range clusterRoles {
		newRoles["ClusterRole "+n] = rules
	}
	for _, o := range objs {
		if o["kind"] == "Role" && dig(o, "metadata", "namespace") == "angband-egress" {
			r, _ := dig(o, "rules").([]any)
			oldRoles["Role angband-egress/"+dig(o, "metadata", "name").(string)] = r
			newRoles["Role angband-egress/"+dig(o, "metadata", "name").(string)] = r
		}
	}
	o, n := grants(t, old, oldRoles), grants(t, now, newRoles)
	// Since step 13b, with angband-api, a user reads and deletes their grants, and no longer writes them: the API does
	// (decision 33). The controller still writes its own.
	for k, rules := range o {
		if strings.Contains(k, " in angband-u-") && !strings.Contains(k, "angband-controller") {
			o[k] = slices.DeleteFunc(slices.Clone(rules), func(r string) bool {
				return slices.Contains([]string{"angband.io/agentgrants/*:create", "angband.io/agentgrants/*:update", "angband.io/agentgrants/*:patch"}, r)
			})
		}
	}
	for id, own := range map[string]string{alice: "User <nil> alice", bob: "Group <nil> bobs"} {
		for _, ns := range []string{v1alpha1.UserNamespace(id), "angband-egress"} {
			k := "User <nil> " + v1alpha1.UserIdentity(id) + " in " + ns
			if len(n[k]) == 0 || !reflect.DeepEqual(n[k], n[own+" in "+ns]) {
				t.Errorf("%s: %v, want what %s holds: %v", k, n[k], own, n[own+" in "+ns])
			}
			delete(n, k)
		}
	}
	if !reflect.DeepEqual(o, n) {
		t.Errorf("rules per subject and namespace differ:\n7g:  %s\nnow: %s", show(o), show(n))
	}

	for _, kind := range []string{"Namespace", "NetworkPolicy", "ConfigMap", "ExternalSecret"} {
		o, n := byKey(old, kind), byKey(now, kind)
		if kind == "ExternalSecret" {
			moved := map[string]map[string]any{}
			for k, v := range n {
				moved[strings.Replace(k, "angband-user-secrets/", "angband-egress/", 1)] = v
			}
			n = moved
		}
		for k, ov := range o {
			nv, ok := n[k]
			switch {
			case !ok:
				t.Errorf("%s %s: no longer rendered", kind, k)
			case kind == "Namespace":
				ol, _ := dig(ov, "metadata", "labels").(map[string]any)
				nl, _ := dig(nv, "metadata", "labels").(map[string]any)
				for lk, lv := range ol {
					if nl[lk] != lv {
						t.Errorf("namespace %s: label %s=%v, was %v", k, lk, nl[lk], lv)
					}
				}
			default:
				for _, f := range []string{"spec", "data"} {
					if kind == "ConfigMap" && strings.HasSuffix(k, "/angband-agents") && f == "data" {
						ov, nv = map[string]any{f: withoutProfiles(ov[f])}, map[string]any{f: withoutProfiles(nv[f])}
					}
					if !reflect.DeepEqual(norm(parsed(ov[f])), norm(parsed(nv[f]))) {
						t.Errorf("%s %s: %s differs:\n7g:  %v\nnow: %v", kind, k, f, ov[f], nv[f])
					}
				}
			}
		}
	}
}

// withoutProfiles is the agents' ConfigMap's data but its profiles, and their format version: since phase 8, step 12a,
// they're Profile objects (format version 5), which no namespace holds. Nor the harnesses (format version 6), with the
// second one's credential and provider. Everything else must still be 7g's.
func withoutProfiles(data any) any {
	c, _ := parsed(data).(map[string]any)
	if cfg, ok := c["config.yaml"].(map[string]any); ok {
		out := map[string]any{}
		for k, v := range cfg {
			switch k {
			case "profiles", "version", "harnesses":
			case "credentials":
				creds := maps.Clone(v.(map[string]any))
				delete(creds, "gemini")
				out[k] = creds
			case "hosts":
				out[k] = slices.DeleteFunc(slices.Clone(v.([]any)), func(h any) bool {
					return slices.Contains([]any{"generativelanguage.googleapis.com", "aiplatform.googleapis.com", "oauth2.googleapis.com"}, h)
				})
			default:
				out[k] = v
			}
		}
		return map[string]any{"config.yaml": out}
	}
	return data
}

func readFixture(t *testing.T, f string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, doc := range bytes.Split(raw, []byte("\n---")) {
		var o map[string]any
		if err := yaml.Unmarshal(doc, &o); err != nil {
			t.Fatal(err)
		}
		if o["kind"] != nil {
			out = append(out, o)
		}
	}
	return out
}

// roleRules indexes the Roles among objs ("Role <ns>/<name>").
func roleRules(objs []map[string]any) map[string][]any {
	out := map[string][]any{}
	for _, o := range objs {
		if o["kind"] == "Role" {
			r, _ := dig(o, "rules").([]any)
			out[fmt.Sprintf("Role %s/%s", dig(o, "metadata", "namespace"), dig(o, "metadata", "name"))] = r
		}
	}
	return out
}

// grants is, for each subject and namespace, the set of (group, resource, name, verb) its RoleBindings grant.
func grants(t *testing.T, objs []map[string]any, roles map[string][]any) map[string][]string {
	t.Helper()
	sets := map[string]map[string]bool{}
	for _, o := range objs {
		if o["kind"] != "RoleBinding" {
			continue
		}
		ns := dig(o, "metadata", "namespace").(string)
		kind, name := dig(o, "roleRef", "kind").(string), dig(o, "roleRef", "name").(string)
		ref := kind + " " + name
		if kind == "Role" {
			ref = "Role " + ns + "/" + name
		}
		rules, ok := roles[ref]
		if !ok {
			t.Errorf("binding %s/%s: no %s", ns, dig(o, "metadata", "name"), ref)
			continue
		}
		subs, _ := dig(o, "subjects").([]any)
		for _, s := range subs {
			who := fmt.Sprintf("%v %v %v in %s", dig(s, "kind"), dig(s, "namespace"), dig(s, "name"), ns)
			if sets[who] == nil {
				sets[who] = map[string]bool{}
			}
			for _, r := range rules {
				for _, g := range list(dig(r, "apiGroups")) {
					for _, res := range list(dig(r, "resources")) {
						names := list(dig(r, "resourceNames"))
						if len(names) == 0 {
							names = []string{"*"}
						}
						for _, n := range names {
							for _, v := range list(dig(r, "verbs")) {
								sets[who][g+"/"+res+"/"+n+":"+v] = true
							}
						}
					}
				}
			}
		}
	}
	out := map[string][]string{}
	for who, s := range sets {
		out[who] = slices.Sorted(maps.Keys(s))
	}
	return out
}

func list(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

func byKey(objs []map[string]any, kind string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, o := range objs {
		if o["kind"] == kind {
			out[fmt.Sprintf("%v/%v", dig(o, "metadata", "namespace"), dig(o, "metadata", "name"))] = o
		}
	}
	return out
}

// norm makes two decoded values comparable whatever decoded them (ints and floats, typed and untyped maps).
func norm(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// parsed reads a ConfigMap's YAML values (config.yaml), so that formatting doesn't count.
func parsed(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	for k, x := range m {
		var y any
		if s, ok := x.(string); ok && yaml.Unmarshal([]byte(s), &y) == nil {
			out[k] = y
			continue
		}
		out[k] = x
	}
	return out
}

func show(g map[string][]string) string {
	var b strings.Builder
	for _, who := range slices.Sorted(maps.Keys(g)) {
		fmt.Fprintf(&b, "\n  %s: %v", who, g[who])
	}
	return b.String()
}
