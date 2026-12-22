//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/internal/agent"
)

const (
	authzDeploy   = "angband-authz"
	catalogCM     = "angband-grants"
	tokensService = "angband-egress-internal" // the gateway's pass-through listener for angband-authz (8444)
	gatewayDeploy = "angband-egress-gateway"
)

// otherRepo is the second test repository (the App is installed on both; grants narrow to one).
func (e *env) otherRepo() string { return strings.Split(e.repo, "/")[0] + "/angband-spike-other" }

// stage2 skips a test that needs the real providers (the claude CLI, a real issuer, quotas).
func stage2(t *testing.T, why string) {
	t.Helper()
	if !E.real {
		t.Skip("stage 2 only (make e2e-real): " + why)
	}
}

// eventually polls f until it returns true, every interval, for at most d.
func eventually(d, every time.Duration, f func() bool) bool {
	for end := time.Now().Add(d); ; time.Sleep(every) {
		if f() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// --- angband-authz: the catalog, its settings, restarts ---

// full is a repository of the test repository's owner, by its full name (step 17: no short names).
func (e *env) full(name string) string {
	owner, _, _ := strings.Cut(e.repo, "/")
	return owner + "/" + name
}

// scoped is how a grant names the repository full (owner/repo) on this cluster (step 14b): in full when the catalog
// names its installation's owner or has none of its own (step 17), the short name otherwise (a catalog from before 14).
func (e *env) scoped(t *testing.T, full string) string {
	t.Helper()
	cm, err := e.kc.CoreV1().ConfigMaps(e.egress).Get(bg(t), catalogCM, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	in, err := agent.ReadCatalog(cm.Data["grants.yaml"])
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Catalog) > 0 || in.Template {
		return full
	}
	_, short, _ := strings.Cut(full, "/")
	return short
}

// editCatalog changes the secret catalog (ConfigMap angband-grants) and returns a function putting it back.
// angband-authz watches it: callers wait for the effect, not for a fixed time.
func (e *env) editCatalog(t *testing.T, edit func(secrets map[string]any)) (restore func()) {
	t.Helper()
	cms := e.kc.CoreV1().ConfigMaps(e.egress)
	cm, err := cms.Get(bg(t), catalogCM, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	orig := cm.Data["grants.yaml"]
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(orig), &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc["secrets"].(map[string]any))
	b, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	cm.Data["grants.yaml"] = string(b)
	if _, err := cms.Update(bg(t), cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	done := false
	restore = func() {
		if done {
			return
		}
		done = true
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cur, err := cms.Get(ctx, catalogCM, metav1.GetOptions{})
		if err == nil {
			cur.Data["grants.yaml"] = orig
			_, err = cms.Update(ctx, cur, metav1.UpdateOptions{})
		}
		if err != nil {
			t.Errorf("catalog not restored: %v", err)
		}
	}
	t.Cleanup(restore)
	return restore
}

// source returns a catalog secret's source map, created if missing.
func source(secrets map[string]any, name string) map[string]any {
	s := secrets[name].(map[string]any)
	src, _ := s["source"].(map[string]any)
	if src == nil {
		src = map[string]any{}
		s["source"] = src
	}
	return src
}

// authzEnv sets (value != "") or removes (value == "") environment variables of angband-authz, and waits for the
// new pods. It returns the previous values, for a later call to put them back.
func (e *env) authzEnv(t *testing.T, set map[string]string) (previous map[string]string) {
	t.Helper()
	deps := e.kc.AppsV1().Deployments(e.egress)
	d, err := deps.Get(bg(t), authzDeploy, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := &d.Spec.Template.Spec.Containers[0]
	previous = map[string]string{}
	for k, v := range set {
		i := slices.IndexFunc(c.Env, func(ev corev1.EnvVar) bool { return ev.Name == k })
		previous[k] = ""
		if i >= 0 {
			previous[k] = c.Env[i].Value
		}
		switch {
		case v == "" && i >= 0:
			c.Env = slices.Delete(c.Env, i, i+1)
		case v != "" && i >= 0:
			c.Env[i].Value = v
		case v != "":
			c.Env = append(c.Env, corev1.EnvVar{Name: k, Value: v})
		}
	}
	if _, err := deps.Update(bg(t), d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.waitAuthz(t)
	return previous
}

// restartAuthz restarts angband-authz (cold caches) and waits for it.
func (e *env) restartAuthz(t *testing.T) {
	t.Helper()
	e.restart(t, authzDeploy)
	e.waitAuthz(t)
}

func (e *env) restart(t *testing.T, deploy string) {
	t.Helper()
	patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"angband.io/e2e-restart":%q}}}}}`, time.Now().Format(time.RFC3339Nano))
	if _, err := e.kc.AppsV1().Deployments(e.egress).Patch(bg(t), deploy, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) waitAuthz(t *testing.T) { t.Helper(); e.waitRollout(t, authzDeploy, "app=angband-authz") }

// waitRollout waits until a Deployment is rolled out AND its old pods are gone: a draining replica keeps serving
// with its old settings and any connection it still holds open (phase 4b's T70 failed on one).
func (e *env) waitRollout(t *testing.T, deploy, selector string) {
	t.Helper()
	ok := eventually(3*time.Minute, time.Second, func() bool {
		d, err := e.kc.AppsV1().Deployments(e.egress).Get(bg(t), deploy, metav1.GetOptions{})
		if err != nil || d.Status.ObservedGeneration < d.Generation {
			return false
		}
		want := ptr.Deref(d.Spec.Replicas, 1)
		if d.Status.UpdatedReplicas != want || d.Status.ReadyReplicas != want || d.Status.Replicas != want {
			return false
		}
		pods, err := e.kc.CoreV1().Pods(e.egress).List(bg(t), metav1.ListOptions{LabelSelector: selector})
		return err == nil && int32(len(pods.Items)) == want
	})
	if !ok {
		t.Fatalf("%s not rolled out after 3 minutes", deploy)
	}
	time.Sleep(2 * time.Second) // the new pods' informers: identity and grants synced
}

// --- NetworkPolicies ---

// withoutNetpols deletes the egress namespace's NetworkPolicies (the "before" of a lockdown check) and returns a
// function that recreates them. Also registered as a cleanup: a failing test never leaves the namespace open.
func (e *env) withoutNetpols(t *testing.T) (restore func()) {
	t.Helper()
	nps := e.kc.NetworkingV1().NetworkPolicies(e.egress)
	list, err := nps.List(bg(t), metav1.ListOptions{})
	if err != nil || len(list.Items) == 0 {
		t.Fatalf("NetworkPolicies in %s: %d, %v", e.egress, len(list.Items), err)
	}
	saved := list.Items
	for _, np := range saved {
		if err := nps.Delete(bg(t), np.Name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(5 * time.Second) // the CNI applies policy changes asynchronously
	done := false
	restore = func() {
		if done {
			return
		}
		done = true
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, np := range saved {
			np := networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: np.Name, Namespace: np.Namespace,
				Labels: np.Labels, Annotations: np.Annotations}, Spec: np.Spec}
			if _, err := nps.Create(ctx, &np, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				t.Errorf("NetworkPolicy %s not restored: %v", np.Name, err)
			}
		}
		time.Sleep(5 * time.Second)
	}
	t.Cleanup(restore)
	return restore
}

// livePod returns a running, not terminating pod of the egress namespace with this label.
func (e *env) livePod(t *testing.T, selector string) *corev1.Pod {
	t.Helper()
	return e.livePodIn(t, e.egress, selector)
}

// livePodIn is livePod, in another namespace.
func (e *env) livePodIn(t *testing.T, ns, selector string) *corev1.Pod {
	t.Helper()
	var found *corev1.Pod
	eventually(time.Minute, time.Second, func() bool {
		pods, err := e.kc.CoreV1().Pods(ns).List(bg(t), metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			return false
		}
		for i := range pods.Items {
			if p := &pods.Items[i]; p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning {
				found = p
				return true
			}
		}
		return false
	})
	if found == nil {
		t.Fatalf("no live pod %s", selector)
	}
	return found
}

// netprobe adds an ephemeral container "netprobe" (the agent image: nc, dig, curl) to a live pod of the egress
// namespace: it shares the pod's network, so the pod's NetworkPolicies apply to it. It returns the pod's name.
func (e *env) netprobe(t *testing.T, selector string) string {
	t.Helper()
	return e.netprobeIn(t, e.egress, selector)
}

// netprobeIn is netprobe, in another namespace.
func (e *env) netprobeIn(t *testing.T, ns, selector string) string {
	t.Helper()
	p := e.livePodIn(t, ns, selector)
	running := func(p *corev1.Pod) bool {
		for _, s := range p.Status.EphemeralContainerStatuses {
			if s.Name == "netprobe" && s.State.Running != nil {
				return true
			}
		}
		return false
	}
	if running(p) {
		return p.Name
	}
	if !slices.ContainsFunc(p.Spec.EphemeralContainers, func(c corev1.EphemeralContainer) bool { return c.Name == "netprobe" }) {
		p.Spec.EphemeralContainers = append(p.Spec.EphemeralContainers, corev1.EphemeralContainer{EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name: "netprobe", Image: e.agentImage, ImagePullPolicy: corev1.PullNever, Command: []string{"sleep", "86400"},
			SecurityContext: &corev1.SecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To[int64](10001),
				AllowPrivilegeEscalation: ptr.To(false), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
		}})
		if _, err := e.kc.CoreV1().Pods(ns).UpdateEphemeralContainers(bg(t), p.Name, p, metav1.UpdateOptions{}); err != nil {
			t.Fatalf("netprobe in %s: %v", p.Name, err)
		}
	}
	if !eventually(time.Minute, time.Second, func() bool {
		cur, err := e.kc.CoreV1().Pods(ns).Get(bg(t), p.Name, metav1.GetOptions{})
		return err == nil && running(cur)
	}) {
		t.Fatalf("netprobe in %s not running", p.Name)
	}
	return p.Name
}

// target is a TCP destination for a reachability check.
type target struct{ name, host, port string }

// reach runs every target in parallel from a container (nc -z, 4 s) and returns name → reachable.
func (e *env) reach(t *testing.T, ns, pod, container string, targets []target) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, tg := range targets {
		wg.Go(func() {
			r := e.execIn(t, ns, pod, container, "nc", "-z", "-w", "4", tg.host, tg.port)
			mu.Lock()
			out[tg.name] = r.exit == 0
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// verdict: every target must be want in a reach result.
func verdict(t *testing.T, when string, got map[string]bool, want bool) {
	t.Helper()
	var bad []string
	for n, ok := range got {
		if ok != want {
			bad = append(bad, n)
		}
	}
	slices.Sort(bad)
	if len(bad) > 0 {
		t.Errorf("%s: want reachable=%v, but not for %v", when, want, bad)
	}
}

// --- AgentGrants ---

// grant creates or replaces an AgentGrant (server-side apply) and deletes it at the end of the test.
func (e *env) grant(t *testing.T, name string, spec map[string]any) {
	t.Helper()
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
		"metadata": map[string]any{"name": name, "namespace": e.ns}, "spec": spec}}
	if err := e.apply(bg(t), u); err != nil {
		t.Fatalf("grant %s: %v", name, err)
	}
	t.Cleanup(func() { e.deleteGrant(t, name) })
}

func (e *env) deleteGrant(t *testing.T, name string) {
	err := e.dyn.Resource(agentGrantGVR).Namespace(e.ns).Delete(context.Background(), name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Errorf("delete grant %s: %v", name, err)
	}
}

// dryRunGrant asks the API server to validate a grant without storing it.
func (e *env) dryRunGrant(t *testing.T, name string, spec map[string]any) error {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "AgentGrant",
		"metadata": map[string]any{"name": name, "namespace": e.ns}, "spec": spec}}
	_, err := e.dyn.Resource(agentGrantGVR).Namespace(e.ns).Create(bg(t), u, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
	return err
}

// patchGrant merges a JSON patch into a grant's spec.
func (e *env) patchGrant(t *testing.T, name string, spec map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"spec": spec})
	if _, err := e.dyn.Resource(agentGrantGVR).Namespace(e.ns).Patch(bg(t), name, types.MergePatchType, b, metav1.PatchOptions{}); err != nil {
		t.Fatalf("patch grant %s: %v", name, err)
	}
}

// restoreGrants puts the fixture grants back as they were (after a test changed or deleted one). Each spec is
// replaced, not applied: the CRD's lists are sets, and server-side apply would merge in another manager's items.
func (e *env) restoreGrants(t *testing.T) {
	t.Helper()
	objs, err := readObjects("manifests/agentgrants.yaml", e.repo)
	if err != nil {
		t.Fatal(err)
	}
	res := e.dyn.Resource(agentGrantGVR).Namespace(e.ns)
	for _, want := range objs {
		cur, err := res.Get(bg(t), want.GetName(), metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			_, err = res.Create(bg(t), want, metav1.CreateOptions{})
		case err == nil:
			cur.Object["spec"] = want.Object["spec"]
			_, err = res.Update(bg(t), cur, metav1.UpdateOptions{})
		}
		if err != nil {
			t.Errorf("grant %s not restored: %v", want.GetName(), err)
		}
	}
}

// accepted returns a grant's Accepted condition as "Status/Reason".
func (e *env) accepted(t *testing.T, name string) string { return e.acceptedIn(t, e.ns, name) }

// grantSecrets are a grant's secrets, joined by commas ("" if it's missing).
func (e *env) grantSecrets(t *testing.T, ns, name string) string {
	u, err := e.dyn.Resource(agentGrantGVR).Namespace(ns).Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		return ""
	}
	s, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "secrets")
	return strings.Join(s, ",")
}

// acceptedIn is a grant's Accepted condition in a namespace: "missing", "none", or status/reason.
func (e *env) acceptedIn(t *testing.T, ns, name string) string {
	u, err := e.dyn.Resource(agentGrantGVR).Namespace(ns).Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		return "missing"
	}
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["type"] == "Accepted" {
			return fmt.Sprintf("%v/%v", m["status"], m["reason"])
		}
	}
	return "none"
}

func (e *env) waitAccepted(t *testing.T, name, want string) string {
	t.Helper()
	var got string
	eventually(15*time.Second, 250*time.Millisecond, func() bool { got = e.accepted(t, name); return got == want })
	return got
}

// canI is `kubectl auth can-i` for a ServiceAccount (a SubjectAccessReview).
func (e *env) canI(t *testing.T, user, verb, ns, resource, sub string) bool {
	t.Helper()
	r, err := e.kc.AuthorizationV1().SubjectAccessReviews().Create(bg(t), &authv1.SubjectAccessReview{Spec: authv1.SubjectAccessReviewSpec{
		User: user, Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + strings.Split(user, ":")[2], "system:authenticated"},
		ResourceAttributes: &authv1.ResourceAttributes{Namespace: ns, Verb: verb, Group: "angband.io", Resource: resource, Subresource: sub},
	}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return r.Status.Allowed
}

var externalSecretGVR = schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1", Resource: "externalsecrets"}

// --- requests from agent pods ---

// ghCode is a GitHub API call with the pod's GH_TOKEN placeholder.
func (e *env) ghCode(t *testing.T, pod, path string, extra ...string) http {
	t.Helper()
	return e.curl(t, pod, strings.Join(extra, " ")+` -H "Authorization: token $GH_TOKEN" -H "Accept: application/vnd.github+json" https://api.github.com`+path)
}

const anthropicVersion = "anthropic-version: 2026-10-21" // the spike's

// model is the smallest current model (stage 2 pays for it; the fake ignores it).
const model = "claude-haiku-5-5"

// anth is a POST to api.anthropic.com with the static placeholder key (or none, key=false).
func (e *env) anth(t *testing.T, pod, path, body string, key bool, extra string) http {
	t.Helper()
	k := ""
	if key {
		k = `-H "x-api-key: $ANTHROPIC_API_KEY"`
	}
	return e.curl(t, pod, fmt.Sprintf(`-m 60 %s -H '%s' -H 'content-type: application/json' -d '%s' %s https://api.anthropic.com%s`, k, anthropicVersion, body, extra, path))
}

// bearer is count_tokens with the federated placeholder.
func (e *env) bearer(t *testing.T, pod string) http {
	t.Helper()
	body := fmt.Sprintf(`{"model":"%s","messages":[{"role":"user","content":"hello"}]}`, model)
	return e.curl(t, pod, fmt.Sprintf(`-m 30 -H "Authorization: Bearer $ANTHROPIC_AUTH_TOKEN" -H '%s' -H 'content-type: application/json' -d '%s' https://api.anthropic.com/v1/messages/count_tokens`, anthropicVersion, body))
}

// count returns how many of angband-authz's records since a time match.
func (e *env) count(t *testing.T, since time.Time, match func(LogLine) bool) int {
	n := 0
	for _, l := range e.authzLogs(t, since) {
		if match(l) {
			n++
		}
	}
	return n
}

func minted(secret string) func(LogLine) bool {
	return func(l LogLine) bool {
		return strings.HasSuffix(l.Str("msg"), "token minted") && l.Str("secret") == secret
	}
}

func denyFor(agent string) func(LogLine) bool {
	return func(l LogLine) bool { return l.Str("msg") == "deny" && l.Str("agent") == agent }
}

// lastDeny is the last deny for an agent since a time (nil if none).
// (By the records' own time: the pods' logs are read one after another, and there are two replicas.)
func (e *env) lastDeny(t *testing.T, since time.Time, agent string) LogLine {
	var last LogLine
	var lastAt time.Time
	for _, l := range e.authzLogs(t, since) {
		at, _ := time.Parse(time.RFC3339Nano, l.Str("time"))
		if denyFor(agent)(l) && !at.Before(lastAt) {
			last, lastAt = l, at
		}
	}
	return last
}

// deletePod deletes an agent pod and waits until it's gone.
func (e *env) deletePod(t *testing.T, name string) {
	t.Helper()
	err := e.kc.CoreV1().Pods(e.ns).Delete(bg(t), name, metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](1)})
	if apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !eventually(time.Minute, 500*time.Millisecond, func() bool {
		_, err := e.kc.CoreV1().Pods(e.ns).Get(bg(t), name, metav1.GetOptions{})
		return apierrors.IsNotFound(err)
	}) {
		t.Fatalf("pod %s still there", name)
	}
}

// waitLogFor is waitLog with a deadline.
func (e *env) waitLogFor(t *testing.T, since time.Time, d time.Duration, match func(LogLine) bool) (LogLine, bool) {
	t.Helper()
	var found LogLine
	ok := eventually(d, 500*time.Millisecond, func() bool {
		for _, l := range e.authzLogs(t, since) {
			if match(l) {
				found = l
				return true
			}
		}
		return false
	})
	return found, ok
}

// gatewayLine polls the gateway's access log since a time for a line containing every string (the log is
// written after the response). It returns the line, or "".
func (e *env) gatewayLine(t *testing.T, since time.Time, has ...string) string {
	t.Helper()
	return e.gatewayLineWithin(t, since, 10*time.Second, has...)
}

// gatewayLineWithin is gatewayLine with a deadline: a TCP proxy's line is written when the connection closes.
func (e *env) gatewayLineWithin(t *testing.T, since time.Time, d time.Duration, has ...string) string {
	t.Helper()
	var found string
	eventually(d, 500*time.Millisecond, func() bool {
	lines:
		for _, l := range strings.Split(e.gatewayLogs(t, since), "\n") {
			for _, s := range has {
				if !strings.Contains(l, s) {
					continue lines
				}
			}
			found = l
			return true
		}
		return false
	})
	return found
}

// waitAllAuthz waits until every angband-authz pod has logged a matching record since a time (a change the
// kubelet propagates to each pod separately, like a Secret's files, reaches the replicas at different times).
func (e *env) waitAllAuthz(t *testing.T, since time.Time, d time.Duration, match func(LogLine) bool) bool {
	t.Helper()
	return eventually(d, 2*time.Second, func() bool {
		pods, err := e.kc.CoreV1().Pods(e.egress).List(bg(t), metav1.ListOptions{LabelSelector: "app=angband-authz"})
		if err != nil || len(pods.Items) == 0 {
			return false
		}
		st := metav1.NewTime(since)
		for _, p := range pods.Items {
			b, err := e.kc.CoreV1().Pods(e.egress).GetLogs(p.Name, &corev1.PodLogOptions{SinceTime: &st}).DoRaw(bg(t))
			// By the records' own time too: sinceTime is padded, and an earlier change (the removal, before the
			// restore) once matched and ended the wait before the new values were loaded.
			if err != nil || !slices.ContainsFunc(ParseLogs(string(b)), func(l LogLine) bool {
				at, err := time.Parse(time.RFC3339Nano, l.Str("time"))
				return err == nil && !at.Before(since) && match(l)
			}) {
				return false
			}
		}
		return true
	})
}

// replacePod deletes a controller's pod and waits for its replacement (same name, new UID) to be ready.
func (e *env) replacePod(t *testing.T, ns, name string) {
	t.Helper()
	old, err := e.kc.CoreV1().Pods(ns).Get(bg(t), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.kc.CoreV1().Pods(ns).Delete(bg(t), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if !eventually(3*time.Minute, time.Second, func() bool {
		p, err := e.kc.CoreV1().Pods(ns).Get(bg(t), name, metav1.GetOptions{})
		return err == nil && p.UID != old.UID && slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
			return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
		})
	}) {
		t.Fatalf("pod %s not replaced", name)
	}
}
