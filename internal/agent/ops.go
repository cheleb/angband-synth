package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/utils/ptr"
)

// GrantGVR is the AgentGrant resource.
var GrantGVR = schema.GroupVersionResource{Group: "angband.io", Version: "v1alpha1", Resource: "agentgrants"}

// Client manages agents in one namespace, with the caller's rights (the CLI: the user's kubeconfig).
type Client struct {
	KC        kubernetes.Interface
	Dyn       dynamic.Interface
	REST      *rest.Config // for exec
	Namespace string
	// Progress, if set, receives one line per step.
	Progress func(format string, args ...any)
	// Grants, if set, writes the grants (create, update, patch): angband-api's own identity, while everything else is
	// the caller's (decision 33: users can't write a grant, so only what the API checked reaches angband-authz).
	// GrantLabels go on every grant it writes. Unset, the grants are written with Dyn, as the rest.
	Grants      dynamic.Interface
	GrantLabels map[string]string
	// Installations, if set, say how the grants name the repository (step 14b): up and extend write owner/repo when an
	// installation names the owner. Unset, the short name, as before.
	Installations *Installations
	// Links, if set, reads the organizations' links to a Google Cloud project (GoogleProjectOf): angband-api's own identity,
	// as users can't read those objects. Unset, Dyn does.
	Links dynamic.Interface
}

// grants is where the grants are written.
func (c *Client) grants() dynamic.NamespaceableResourceInterface {
	if c.Grants != nil {
		return c.Grants.Resource(GrantGVR)
	}
	return c.Dyn.Resource(GrantGVR)
}

// patchGrant merge-patches a grant with the writer, putting GrantLabels back: a grant from before them is adopted.
func (c *Client) patchGrant(ctx context.Context, name string, patch map[string]any) error {
	if len(c.GrantLabels) > 0 {
		meta, _ := patch["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			patch["metadata"] = meta
		}
		meta["labels"] = c.GrantLabels
	}
	p, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	_, err = c.grants().Namespace(c.Namespace).Patch(ctx, name, types.MergePatchType, p, metav1.PatchOptions{})
	return c.grantErr(name, err)
}

// grantErr says, when a user's kubeconfig can't write a grant, that angband-api writes them.
func (c *Client) grantErr(name string, err error) error {
	if err == nil {
		return nil
	}
	if c.Grants == nil && apierrors.IsForbidden(err) {
		return fmt.Errorf("grant %s: %w (where angband-api runs, it writes the grants: angband login, then without -n)", name, err)
	}
	return fmt.Errorf("grant %s: %w", name, err)
}

func (c *Client) say(format string, args ...any) {
	if c.Progress != nil {
		c.Progress(format, args...)
	}
}

// UpOptions say which agent to start.
type UpOptions struct {
	Owner, Repo string
	Name        string // default Name(Repo)
	Profile     string // default "repo-rw"
	TTL         time.Duration
	Credentials map[string]string // provider → choice (format 4); a provider left out gets its default
	// Granted says whether the caller may have a choice marked byGrant (the organization's access); nil: anyone may,
	// angband-authz still checks. Asked before anything is made.
	Granted func(provider, choice string, pr Provider) error
}

// DefaultProfile is the profile up uses without --profile.
const DefaultProfile = "repo-rw"

// Up starts an agent, or resumes a start that stopped half-way: the grant first, accepted before the agent starts
// (it never sees a 403), then the StatefulSet, which then owns the grant, then the clone. Rerunning it is harmless;
// it doesn't change an existing agent (only its grant's expiry and contents, from the profile).
func (c *Client) Up(ctx context.Context, o UpOptions) error {
	if o.Name == "" {
		n, err := Name(o.Repo)
		if err != nil {
			return err
		}
		o.Name = n
	}
	if o.Profile == "" {
		o.Profile = DefaultProfile
	}
	cfg, err := LoadConfig(ctx, c.KC, c.Dyn, c.Namespace)
	if err != nil {
		return err
	}
	profile, err := cfg.Profile(o.Profile)
	if err != nil {
		return err
	}
	creds, err := cfg.CredentialsOf(profile)
	if err != nil {
		return err
	}
	// The credentials, of the profile's harness only: a flag first, then the user's own preference (angband-user), then
	// the cluster's default.
	prefs, err := UserCredentials(ctx, c.KC, c.Namespace, creds)
	if err != nil {
		return err
	}
	chosen := maps.Clone(o.Credentials)
	if chosen == nil {
		chosen = map[string]string{}
	}
	for _, prov := range slices.Sorted(maps.Keys(prefs)) {
		if _, flag := chosen[prov]; !flag {
			chosen[prov] = prefs[prov]
			c.say("credential %s=%s (your preference, ConfigMap %s)", prov, prefs[prov], UserConfigMapName)
		}
	}
	o.Credentials = chosen
	final := creds.Chosen(chosen)
	if o.Granted != nil {
		for _, prov := range slices.Sorted(maps.Keys(final)) {
			if c, ok := creds[prov].Choices[final[prov]]; ok && c.ByGrant {
				if err := o.Granted(prov, final[prov], creds[prov]); err != nil {
					return err
				}
			}
		}
	}
	if err := c.Installations.NotInstalled(o.Owner); err != nil {
		return err
	}
	project, err := c.googleEnv(ctx, creds, final, o.Owner)
	if err != nil {
		return err
	}
	gw, err := c.KC.CoreV1().Services(cfg.Gateway.Namespace).Get(ctx, cfg.Gateway.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("the egress gateway's Service (its address goes in the agent's hostAliases): %w", err)
	}
	spec := Spec{Name: o.Name, Namespace: c.Namespace, Owner: o.Owner, Repo: o.Repo, Profile: o.Profile,
		ExpiresAt: time.Now().Add(o.TTL), GatewayIP: gw.Spec.ClusterIP, Credentials: o.Credentials,
		Scoped: c.Installations.ScopeName(o.Owner, o.Repo), Project: project}
	grant, err := Grant(cfg, spec)
	if err != nil {
		return err
	}
	set, err := StatefulSet(cfg, spec)
	if err != nil {
		return err
	}
	// A name belongs to one repository.
	existing, err := c.KC.AppsV1().StatefulSets(c.Namespace).Get(ctx, set.Name, metav1.GetOptions{})
	switch {
	case err == nil:
		if r := existing.Annotations[AnnotationRepo]; r != o.Owner+"/"+o.Repo {
			return refuse(Taken, "agent %s already exists, for %s: choose another name with --name", o.Name, r)
		}
	case apierrors.IsNotFound(err):
		existing = nil
		// A new agent only: one that exists keeps its image.
		if err := cfg.CheckImage(ctx, c.Dyn, profile); err != nil {
			return err
		}
	default:
		return err
	}

	// 1. The grant, and angband-authz's verdict on it.
	if err := c.applyGrant(ctx, grant); err != nil {
		return err
	}
	c.say("grant %s: %s, %s until %s", o.Name, strings.Join(grant.Spec.Secrets, ", "), strings.Join(grant.Spec.Hosts, ", "),
		grant.Spec.ExpiresAt.Format(time.RFC3339))
	if err := c.waitAccepted(ctx, o.Name, 30*time.Second); err != nil {
		return err
	}
	// 2. The agent.
	if existing == nil {
		if existing, err = c.KC.AppsV1().StatefulSets(c.Namespace).Create(ctx, set, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("agent %s: %w", o.Name, err)
		}
		c.say("agent %s: created (pod %s)", o.Name, PodName(o.Name))
	}
	// 3. The StatefulSet owns the grant: deleting the agent deletes its grant (garbage collection).
	owner := map[string]any{"metadata": map[string]any{"ownerReferences": []any{map[string]any{
		"apiVersion": "apps/v1", "kind": "StatefulSet", "name": existing.Name, "uid": string(existing.UID)}}}}
	if err := c.patchGrant(ctx, o.Name, owner); err != nil {
		return fmt.Errorf("owner: %w", err)
	}
	if err := c.waitReady(ctx, o.Name, existing, 3*time.Minute); err != nil {
		return err
	}
	// 4. The image follows a contract version this package supports (docs/guide/10-agent-images.md), or nothing is
	// cloned. The agent stays, for angband check; rerunning up after fixing the image resumes here.
	v, err := c.Contract(ctx, o.Name)
	if err != nil {
		return err
	}
	c.say("agent %s: image follows contract version %d", o.Name, v)
	if r, ok, err := c.checkHarness(ctx, o.Name, v); err != nil {
		return err
	} else if ok && !r.OK {
		return refuse(Refused, "agent %s: its image %s: name another image or harness in its profile, and `angband down %s` to remove it", o.Name, r.Detail, o.Name)
	}
	// 5. The clone, once (the workspace persists). The URL and the directory are arguments, not script text. An empty
	// repository clones too (an agent may push its first commit), with no commit to show.
	script := `cd ` + WorkspaceDir + ` && { [ -d "$2/.git" ] || git clone -q "$1" "$2"; } && ` +
		`if git -C "$2" rev-parse -q --verify HEAD >/dev/null; then git -C "$2" log --oneline -1; else echo "no commit yet (an empty repository)"; fi`
	var out, errb strings.Builder
	code, err := c.Exec(ctx, o.Name, ExecOptions{Command: []string{"sh", "-c", script, "sh", CloneURL(cfg, spec), o.Repo},
		NoWorkdir: true, Stdout: &out, Stderr: &errb})
	if err != nil {
		return err
	}
	if code != 0 {
		return refuse(Refused, "clone %s: exit %d: %s", CloneURL(cfg, spec), code, strings.TrimSpace(errb.String()))
	}
	c.say("agent %s up: %s at %s", o.Name, o.Owner+"/"+o.Repo, strings.TrimSpace(out.String()))
	return nil
}

func (c *Client) applyGrant(ctx context.Context, g interface{ DeepCopyObject() runtime.Object }) error {
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(g)
	if err != nil {
		return err
	}
	u := &unstructured.Unstructured{Object: m}
	unstructured.RemoveNestedField(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "creationTimestamp")
	labels := u.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, c.GrantLabels)
	u.SetLabels(labels)
	// Read with the caller's rights, written with the writer's.
	cur, err := c.Dyn.Resource(GrantGVR).Namespace(c.Namespace).Get(ctx, u.GetName(), metav1.GetOptions{})
	res := c.grants().Namespace(c.Namespace)
	switch {
	case apierrors.IsNotFound(err):
		_, err = res.Create(ctx, u, metav1.CreateOptions{})
	case err == nil:
		// Keep its owner; replace the spec and labels (the profile may have changed).
		cur.Object["spec"] = u.Object["spec"]
		cur.SetLabels(u.GetLabels())
		_, err = res.Update(ctx, cur, metav1.UpdateOptions{})
	}
	return c.grantErr(u.GetName(), err)
}

// accepted is the grant's Accepted condition: status, reason, message ("" if missing).
func (c *Client) accepted(ctx context.Context, name string) (status, reason, msg string, err error) {
	u, err := c.Dyn.Resource(GrantGVR).Namespace(c.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", "", "", err
	}
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, x := range conds {
		m, _ := x.(map[string]any)
		if m["type"] == "Accepted" {
			// angband-authz writes the condition for the grant's current generation.
			if g, _ := m["observedGeneration"].(int64); g != 0 && g != u.GetGeneration() {
				return "", "", "", nil
			}
			s, _ := m["status"].(string)
			r, _ := m["reason"].(string)
			mm, _ := m["message"].(string)
			return s, r, mm, nil
		}
	}
	return "", "", "", nil
}

func (c *Client) waitAccepted(ctx context.Context, name string, d time.Duration) error {
	var s, r, m string
	err := wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, d, true, func(ctx context.Context) (bool, error) {
		var err error
		s, r, m, err = c.accepted(ctx, name)
		return s != "", err
	})
	switch {
	case s == "True":
		return nil
	case s == "False":
		return refuse(Refused, "grant %s not accepted by angband-authz: %s: %s", name, r, m)
	default:
		return refuse(Unavailable, "grant %s: no verdict from angband-authz within %s (is it running?): %v", name, d, err)
	}
}

// waitReady waits for set's pod. Right after a down, the pod of that name is still the old agent's: ready, on a
// workspace that may be going away with it.
func (c *Client) waitReady(ctx context.Context, name string, set *appsv1.StatefulSet, d time.Duration) error {
	var last string
	err := wait.PollUntilContextTimeout(ctx, time.Second, d, true, func(ctx context.Context) (bool, error) {
		p, err := c.KC.CoreV1().Pods(c.Namespace).Get(ctx, PodName(name), metav1.GetOptions{})
		if err != nil {
			last = err.Error()
			return false, nil
		}
		if !metav1.IsControlledBy(p, set) {
			last = "the previous agent of that name is still stopping"
			return false, nil
		}
		last = podState(p)
		return slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
			return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
		}), nil
	})
	if err != nil {
		return refuse(TooSlow, "agent %s not ready within %s: %s", name, d, last)
	}
	return nil
}

func podState(p *corev1.Pod) string {
	for _, s := range p.Status.ContainerStatuses {
		if w := s.State.Waiting; w != nil {
			return w.Reason + ": " + w.Message
		}
	}
	return string(p.Status.Phase)
}

// Extend moves the agent's grant's expiry to now + ttl.
func (c *Client) Extend(ctx context.Context, name string, ttl time.Duration) (time.Time, error) {
	at := time.Now().Add(ttl).UTC().Truncate(time.Second)
	patch := map[string]any{"spec": map[string]any{"expiresAt": at.Format(time.RFC3339)}}
	// The grant names its repository (angband-authz checks the organization's access on its owner): a grant from
	// before it did gets it from its StatefulSet.
	if c.KC != nil {
		if set, err := c.KC.AppsV1().StatefulSets(c.Namespace).Get(ctx, StatefulSetName(name), metav1.GetOptions{}); err == nil {
			if r := set.Annotations[AnnotationRepo]; r != "" {
				patch["metadata"] = map[string]any{"annotations": map[string]any{AnnotationRepo: r}}
				scopes, err := c.renamedScopes(ctx, name, r)
				if err != nil {
					return time.Time{}, err
				}
				if len(scopes) > 0 {
					patch["spec"].(map[string]any)["scopes"] = scopes
				}
			}
		}
	}
	if err := c.patchGrant(ctx, name, patch); err != nil {
		return time.Time{}, err
	}
	return at, nil
}

// renamedScopes are the grant's scopes on its repository whose name changes with Installations (step 14b): a grant
// from before them, with the short name, gets the full one at its extension. Nil when nothing changes, or without
// Installations.
func (c *Client) renamedScopes(ctx context.Context, name, repository string) (map[string]any, error) {
	if c.Installations == nil {
		return nil, nil
	}
	owner, repo, err := ParseRepo(repository)
	if err != nil {
		return nil, nil
	}
	if err := c.Installations.NotInstalled(owner); err != nil {
		return nil, err
	}
	want := c.Installations.ScopeName(owner, repo)
	g, err := c.Dyn.Resource(GrantGVR).Namespace(c.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, nil // the patch says it
	}
	scopes, _, _ := unstructured.NestedMap(g.Object, "spec", "scopes")
	out := map[string]any{}
	for k, v := range scopes {
		repos, _, _ := unstructured.NestedStringSlice(map[string]any{"s": v}, "s", "repositories")
		if len(repos) == 1 && repos[0] != want && (strings.EqualFold(repos[0], repo) || strings.EqualFold(repos[0], repository)) {
			out[k] = map[string]any{"repositories": []any{want}}
		}
	}
	return out, nil
}

// Status is one agent's state.
type Status struct {
	Name, Repo string
	Pod        string // Ready, or the pod's state
	Grant      string // Accepted, or why not
	ExpiresAt  time.Time
	Workspace  string // the volume's phase
	// Harness is the coding agent it runs, as recorded at its start; empty for an agent from before the record.
	Harness string
	// Secrets and Hosts are the grant's: what the agent may use and reach.
	Secrets, Hosts []string
}

// List is the state of every agent in the namespace (name == "") or of one.
func (c *Client) List(ctx context.Context, name string) ([]Status, error) {
	sel := "app=angband-agent"
	if name != "" {
		sel = LabelAgent + "=" + name
	}
	sets, err := c.KC.AppsV1().StatefulSets(c.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return nil, err
	}
	var out []Status
	for _, s := range sets.Items {
		n := s.Labels[LabelAgent]
		st := Status{Name: n, Repo: s.Annotations[AnnotationRepo], Harness: s.Annotations[AnnotationHarness], Pod: "missing", Grant: "missing", Workspace: "missing"}
		if p, err := c.KC.CoreV1().Pods(c.Namespace).Get(ctx, PodName(n), metav1.GetOptions{}); err == nil {
			st.Pod = podState(p)
			if slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue }) {
				st.Pod = "Ready"
			}
		}
		if g, err := c.Dyn.Resource(GrantGVR).Namespace(c.Namespace).Get(ctx, n, metav1.GetOptions{}); err == nil {
			if e, ok, _ := unstructured.NestedString(g.Object, "spec", "expiresAt"); ok {
				st.ExpiresAt, _ = time.Parse(time.RFC3339, e)
			}
			st.Secrets, _, _ = unstructured.NestedStringSlice(g.Object, "spec", "secrets")
			st.Hosts, _, _ = unstructured.NestedStringSlice(g.Object, "spec", "hosts")
			s, r, m, _ := c.accepted(ctx, n)
			switch s {
			case "True":
				st.Grant = "Accepted"
			case "":
				st.Grant = "pending"
			default:
				st.Grant = r + ": " + m
			}
		}
		if v, err := c.KC.CoreV1().PersistentVolumeClaims(c.Namespace).Get(ctx, "workspace-"+PodName(n), metav1.GetOptions{}); err == nil {
			st.Workspace = string(v.Status.Phase)
		}
		out = append(out, st)
	}
	if name != "" && len(out) == 0 {
		return nil, fmt.Errorf("no agent %s in %s", name, c.Namespace)
	}
	return out, nil
}

// Down deletes the agent: its StatefulSet, and with it the pod, the grant (owned) and, unless keepWorkspace, the
// workspace volume (retention policy). It waits until the grant is gone: from then on the agent's requests are
// denied, even if its pod is still stopping.
func (c *Client) Down(ctx context.Context, name string, keepWorkspace bool) error {
	sts := c.KC.AppsV1().StatefulSets(c.Namespace)
	if _, err := sts.Get(ctx, StatefulSetName(name), metav1.GetOptions{}); err != nil {
		return fmt.Errorf("agent %s: %w", name, err)
	}
	if keepWorkspace {
		p := `{"spec":{"persistentVolumeClaimRetentionPolicy":{"whenDeleted":"Retain"}}}`
		if _, err := sts.Patch(ctx, StatefulSetName(name), types.MergePatchType, []byte(p), metav1.PatchOptions{}); err != nil {
			return err
		}
	}
	if err := sts.Delete(ctx, StatefulSetName(name), metav1.DeleteOptions{PropagationPolicy: ptr.To(metav1.DeletePropagationBackground)}); err != nil {
		return err
	}
	err := wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, time.Minute, true, func(ctx context.Context) (bool, error) {
		_, err := c.Dyn.Resource(GrantGVR).Namespace(c.Namespace).Get(ctx, name, metav1.GetOptions{})
		return apierrors.IsNotFound(err), nil
	})
	if err != nil {
		return fmt.Errorf("agent %s deleted, but its grant is still there after a minute: delete it (kubectl delete agentgrant %s)", name, name)
	}
	return nil
}

// ExecOptions is a command to run in the agent.
type ExecOptions struct {
	Command        []string
	Harness        bool // the agent's harness, as recorded at its start, in place of Command
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	TTY            bool
	Size           remotecommand.TerminalSizeQueue
	NoWorkdir      bool // run in the container's working directory, not the clone
}

// Exec runs a command in the agent, in its clone (falling back to the workspace), and returns its exit code.
func (c *Client) Exec(ctx context.Context, name string, o ExecOptions) (int, error) {
	cmd := o.Command
	if o.Harness || !o.NoWorkdir {
		set, err := c.KC.AppsV1().StatefulSets(c.Namespace).Get(ctx, StatefulSetName(name), metav1.GetOptions{})
		if err != nil {
			return 0, fmt.Errorf("agent %s: %w", name, err)
		}
		if o.Harness {
			h := set.Annotations[AnnotationHarness]
			if h == "" {
				return 0, NoHarness(name)
			}
			cmd = []string{"sh", "-c", openHarness, HarnessDir, h}
		}
		_, repo, _ := strings.Cut(set.Annotations[AnnotationRepo], "/")
		cmd = append([]string{"sh", "-c", `cd "` + WorkspaceDir + `/$0" 2>/dev/null || cd ` + WorkspaceDir + `; exec "$@"`, repo}, cmd...)
	}
	req := c.KC.CoreV1().RESTClient().Post().Resource("pods").Namespace(c.Namespace).Name(PodName(name)).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{Container: Container, Command: cmd, Stdin: o.Stdin != nil,
			Stdout: o.Stdout != nil, Stderr: o.Stderr != nil && !o.TTY, TTY: o.TTY}, scheme.ParameterCodec)
	// WebSocket first, SPDY if the API server or a proxy doesn't upgrade (as kubectl does).
	ws, err := remotecommand.NewWebSocketExecutor(c.REST, "GET", req.URL().String())
	if err != nil {
		return 0, err
	}
	spdy, err := remotecommand.NewSPDYExecutor(c.REST, "POST", req.URL())
	if err != nil {
		return 0, err
	}
	ex, err := remotecommand.NewFallbackExecutor(ws, spdy, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	if err != nil {
		return 0, err
	}
	so := remotecommand.StreamOptions{Stdin: o.Stdin, Stdout: o.Stdout, Tty: o.TTY, TerminalSizeQueue: o.Size}
	if !o.TTY {
		so.Stderr = o.Stderr
	}
	err = ex.StreamWithContext(ctx, so)
	var ee utilexec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &ee):
		return ee.ExitStatus(), nil
	default:
		return 0, fmt.Errorf("exec in agent %s: %w", name, err)
	}
}

// Decision is one of angband-authz's log records for an agent.
type Decision struct {
	Time   time.Time
	Record map[string]any
}

// Past is what was read of an agent's decisions: where following them starts, so that none is missed in between.
type Past struct {
	Decisions []Decision
	since     time.Time
	read      time.Time // when the reading started
}

// overlap is how much of the past following reads again: for a decision made while it was read, and for a node's clock
// that isn't ours.
const overlap = time.Minute

// key tells a record from another.
func (d Decision) key() string {
	b, _ := json.Marshal(d.Record)
	return string(b)
}

// DirectLogs and DirectFollow read angband-authz's records for an agent of c's namespace straight from its pods'
// logs, with c's own rights: for angband-api, which reads them as itself (pods/log in angband-authz's namespace)
// for the namespace of the user it has authenticated (plans/phase-8-api-and-web.md, decision 10). cfg is the
// agents' configuration of that namespace (LoadConfig), read as the user.
func (c *Client) DirectLogs(ctx context.Context, cfg *Config, name string, since time.Time) (*Past, error) {
	return c.directLogs(ctx, cfg, name, since)
}

func (c *Client) DirectFollow(ctx context.Context, cfg *Config, name string, past *Past, emit func(Decision)) error {
	return c.directFollow(ctx, cfg, name, past, emit)
}

// directLogs reads angband-authz's records for the agent since a time from its pods' logs, from every replica, in
// time order: for whoever may read them (an admin, or angband-api for a user's namespace).
func (c *Client) directLogs(ctx context.Context, cfg *Config, name string, since time.Time) (*Past, error) {
	read := time.Now()
	pods, err := c.authzPods(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var out []Decision
	st := metav1.NewTime(since)
	for _, p := range pods {
		b, err := c.KC.CoreV1().Pods(cfg.Authz.Namespace).GetLogs(p, &corev1.PodLogOptions{SinceTime: &st}).DoRaw(ctx)
		if err != nil {
			return nil, fmt.Errorf("angband-authz's log (%s): %w", p, err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if d, ok := decisionFor(line, c.Namespace, name); ok && !d.Time.Before(since) {
				out = append(out, d)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Decision) int { return a.Time.Compare(b.Time) })
	return &Past{Decisions: out, since: since, read: read}, nil
}

// directFollow streams angband-authz's records for the agent from its pods' logs, until ctx ends: those that aren't in
// past, which directLogs read. Its end is read again, without what it has: a decision made between the two isn't lost.
func (c *Client) directFollow(ctx context.Context, cfg *Config, name string, past *Past, emit func(Decision)) error {
	pods, err := c.authzPods(ctx, cfg)
	if err != nil {
		return err
	}
	from := past.read.Add(-overlap)
	if from.Before(past.since) {
		from = past.since
	}
	seen := map[string]bool{}
	for _, d := range past.Decisions {
		if !d.Time.Before(from.Truncate(time.Second)) { // the log's start is to the second
			seen[d.key()] = true
		}
	}
	st := metav1.NewTime(from)
	ch, errs := make(chan Decision), make(chan error, len(pods))
	for _, p := range pods {
		go func() {
			r, err := c.KC.CoreV1().Pods(cfg.Authz.Namespace).GetLogs(p, &corev1.PodLogOptions{Follow: true, SinceTime: &st}).Stream(ctx)
			if err != nil {
				errs <- fmt.Errorf("angband-authz's log (%s): %w", p, err)
				return
			}
			defer func() { _ = r.Close() }()
			dec := json.NewDecoder(r)
			for {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					errs <- nil
					return
				}
				if d, ok := decisionFor(string(raw), c.Namespace, name); ok {
					select {
					case ch <- d:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
	for done := 0; done < len(pods); {
		select {
		case d := <-ch:
			if !d.Time.Before(past.since) && !seen[d.key()] {
				emit(d)
			}
		case err := <-errs:
			if err != nil {
				return err
			}
			done++
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

func (c *Client) authzPods(ctx context.Context, cfg *Config) ([]string, error) {
	sel := metav1.FormatLabelSelector(&metav1.LabelSelector{MatchLabels: cfg.Authz.Labels})
	l, err := c.KC.CoreV1().Pods(cfg.Authz.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return nil, fmt.Errorf("angband-authz's pods (%s in %s): %w", sel, cfg.Authz.Namespace, err)
	}
	var names []string
	for _, p := range l.Items {
		names = append(names, p.Name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no angband-authz pod (%s in %s)", sel, cfg.Authz.Namespace)
	}
	return names, nil
}

// decisionFor reads a decision about the agent in namespace. A line with no namespace (angband-authz before 7g) is
// taken as the agent's: there was one agents' namespace then. Only a request's verdict is a decision: angband-authz
// names the agent in other lines too (its pod mapped, removed), which have no request, and no namespace.
func decisionFor(line, namespace, agent string) (Decision, bool) {
	var m map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &m) != nil || m["agent"] != agent || (m["msg"] != "allow" && m["msg"] != "deny") {
		return Decision{}, false
	}
	if ns, ok := m["namespace"].(string); ok && ns != "" && ns != namespace {
		return Decision{}, false
	}
	s, _ := m["time"].(string)
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return Decision{}, false
	}
	return Decision{Time: t, Record: m}, true
}

// Line is a decision on one line: time, decision, method host path, and the reason of a deny.
func (d Decision) Line() string {
	str := func(k string) string { s, _ := d.Record[k].(string); return s }
	verdict := str("msg") // angband-authz's record
	if verdict == "" {
		verdict = str("verdict") // angband-api's decision
	}
	line := fmt.Sprintf("%s %-5s %s %s%s", d.Time.Local().Format("15:04:05.000"), verdict, str("method"), str("host"), str("path"))
	if r := str("reason"); r != "" {
		line += "  (" + r + ")"
	}
	if s, ok := d.Record["secrets"].([]any); ok && len(s) > 0 {
		var names []string
		for _, x := range s {
			names = append(names, fmt.Sprint(x))
		}
		line += "  [" + strings.Join(names, ",") + "]"
	}
	return line
}
