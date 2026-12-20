//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"
	"k8s.io/utils/ptr"
)

var (
	real        = flag.Bool("real", false, "stage 2: the real GitHub and Anthropic, on a cluster with real credentials (OrbStack)")
	wantCtx     = flag.String("context", "", "the kube context the tests must run against (default: kind-angband-e2e, or orbstack with -real)")
	credsDir    = flag.String("creds", "", "the local files with the values loaded in the cluster (default: .scratch/e2e/creds, or ~/.config/angband-spike with -real)")
	ignoreProbe = flag.Bool("ignore-probe", false, "run the tests even if the NetworkPolicy probe failed (mutation runs only: decision 9)")
	repoFlag    = flag.String("repo", "", "owner/name of the test repository (default: angband-e2e/angband-spike, or AngbandSpikeOrg/angband-spike with -real)")
)

// E is the test environment, set up once by TestMain.
var E *env

type env struct {
	real       bool
	cfg        *rest.Config
	kc         kubernetes.Interface
	dyn        dynamic.Interface
	ns, egress string
	repo       string // owner/name
	creds      string
	agentImage string
}

var agentGrantGVR = schema.GroupVersionResource{Group: "angband.io", Version: "v1alpha1", Resource: "agentgrants"}

func TestMain(m *testing.M) {
	flag.Parse()
	e, err := setup()
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(2)
	}
	E = e
	redactor, _ = e.newDetector(context.Background()) // nil if no value at all: then there's nothing to redact
	os.Exit(m.Run())
}

func setup() (*env, error) {
	e := &env{real: *real, ns: "angband-agents", egress: "angband-egress"}
	ctxName, creds, repo, image := "kind-angband-e2e", "../../.scratch/e2e/creds", "angband-e2e/angband-spike", "angband-e2e-agent:e2e"
	if e.real {
		home, _ := os.UserHomeDir()
		ctxName, creds, repo, image = "orbstack", filepath.Join(home, ".config/angband-spike"), "AngbandSpikeOrg/angband-spike", "angband/agent:dev"
	}
	e.creds = firstNonEmpty(*credsDir, creds)
	e.repo = firstNonEmpty(*repoFlag, repo)
	e.agentImage = image
	ctxName = firstNonEmpty(*wantCtx, ctxName)

	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	raw, err := rules.Load()
	if err != nil {
		return nil, err
	}
	if raw.CurrentContext != ctxName {
		return nil, fmt.Errorf("the current context is %q, not %q: refusing (KUBECONFIG=.scratch/e2e/kubeconfig for stage 1)", raw.CurrentContext, ctxName)
	}
	e.cfg, err = clientcmd.NewDefaultClientConfig(*raw, nil).ClientConfig()
	if err != nil {
		return nil, err
	}
	e.cfg.QPS, e.cfg.Burst = 50, 100
	if e.kc, err = kubernetes.NewForConfig(e.cfg); err != nil {
		return nil, err
	}
	if e.dyn, err = dynamic.NewForConfig(e.cfg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Before changing anything: ArgoCD's self-heal would undo what the tests change (NetworkPolicies removed for a
	// control, the catalog edited), mid-run, and the controls would fail for the wrong reason.
	if err := autoSyncPaused(ctx, e.dyn); err != nil {
		return nil, err
	}
	if err := e.applyFile(ctx, "manifests/agentgrants.yaml"); err != nil {
		return nil, fmt.Errorf("grants: %w", err)
	}
	if !e.real {
		// OrbStack's users have theirs by hand (docs/installation.md).
		if err := e.federatedBaseline(ctx); err != nil {
			return nil, fmt.Errorf("the users' grants of the organization's access: %w", err)
		}
	}
	return e, nil
}

// federatedBaseline gives Alice and Bob, and only them, the organization's access on the test repository's
// organization, for agents and runs (step 15b: without it, the default credential, federated, is refused): exactly
// that, whatever a test left. Carol has none.
func (e *env) federatedBaseline(ctx context.Context) error {
	owner, _, _ := strings.Cut(e.repo, "/")
	for _, id := range []string{aliceID, bobID} {
		for _, p := range []string{`{"spec":{"federated":null}}`,
			fmt.Sprintf(`{"spec":{"federated":{%q:{"agents":true,"runs":true}}}}`, strings.ToLower(owner))} {
			if _, err := e.dyn.Resource(userGVR).Patch(ctx, id, types.MergePatchType, []byte(p), metav1.PatchOptions{}); err != nil {
				return err
			}
		}
	}
	return nil
}

// probeOK: the NetworkPolicy probe passed. Every test needs it (agent() checks): on a cluster that doesn't
// enforce NetworkPolicy, the lockdown tests would pass or fail for the wrong reasons.
var probeOK bool

// TestNetworkPolicyProbe runs first (it's the first test of the first e2e file). In the agents' namespace, a probe
// pod (the agents' policies select every pod) must not reach the API server's endpoint; an allow policy for that
// pod alone must open it, and its removal close it again. Policies are additive, so the probe adds an allow
// rather than a deny.
func TestNetworkPolicyProbe(t *testing.T) {
	es, err := E.kc.DiscoveryV1().EndpointSlices("default").List(bg(t), metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=kubernetes"})
	if err != nil || len(es.Items) == 0 || len(es.Items[0].Endpoints) == 0 {
		t.Fatalf("the API server's EndpointSlice: %v", err)
	}
	ip, port := es.Items[0].Endpoints[0].Addresses[0], *es.Items[0].Ports[0].Port
	pod := E.agentPod(t, "netpol-probe", "", agentOpts{noLabel: true})
	pod.Labels["app"] = "netpol-probe"
	E.deletePod(t, pod.Name)
	if _, err := E.kc.CoreV1().Pods(E.ns).Create(bg(t), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { E.deletePod(t, pod.Name) })
	E.waitReady(t, pod.Name)
	reach := func() bool { return E.sh(t, pod.Name, fmt.Sprintf("nc -z -w 4 %s %d", ip, port)).exit == 0 }

	// A new pod's policies may be enforced a moment after it is Ready (the CNI programs them on its own time): wait for
	// it, as for the allow policy below. Never closed within the wait: not enforced.
	if !eventually(30*time.Second, 2*time.Second, func() bool { return !reach() }) {
		t.Fatalf("the probe reaches the API server (%s:%d) under the agents' policies: NetworkPolicy isn't enforced", ip, port)
	}
	np := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "e2e-probe-allow", Namespace: E.ns},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "netpol-probe"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: ip + "/32"}}},
				Ports: []networkingv1.NetworkPolicyPort{{Port: ptr.To(intstr.FromInt32(port))}},
			}},
		},
	}
	nps := E.kc.NetworkingV1().NetworkPolicies(E.ns)
	if _, err := nps.Create(bg(t), np, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	removed := false
	remove := func() {
		if !removed {
			removed = true
			_ = nps.Delete(bg(t), np.Name, metav1.DeleteOptions{})
		}
	}
	t.Cleanup(remove)
	if !eventually(30*time.Second, 2*time.Second, reach) {
		t.Fatal("an allow policy for the probe doesn't open the API server: NetworkPolicy isn't enforced as written")
	}
	remove()
	if !eventually(30*time.Second, 2*time.Second, func() bool { return !reach() }) {
		t.Fatal("the probe still reaches the API server after the allow policy was removed")
	}
	probeOK = true
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// applyFile server-side applies every object of a YAML file (AgentGrants).
func (e *env) applyFile(ctx context.Context, path string) error {
	objs, err := readObjects(path)
	if err != nil {
		return err
	}
	for _, u := range objs {
		if err := e.apply(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

func readObjects(path string) ([]*unstructured.Unstructured, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []*unstructured.Unstructured
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		u := &unstructured.Unstructured{}
		if err := dec.Decode(&u.Object); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, err
		}
		if len(u.Object) > 0 {
			out = append(out, u)
		}
	}
}

func (e *env) apply(ctx context.Context, u *unstructured.Unstructured) error {
	gvk := u.GroupVersionKind()
	var gvr schema.GroupVersionResource
	switch gvk.Kind {
	case "AgentGrant":
		gvr = agentGrantGVR
	default:
		return fmt.Errorf("apply: kind %s not handled", gvk.Kind)
	}
	b, err := u.MarshalJSON()
	if err != nil {
		return err
	}
	_, err = e.dyn.Resource(gvr).Namespace(u.GetNamespace()).Patch(ctx, u.GetName(), types.ApplyPatchType, b,
		metav1.PatchOptions{FieldManager: "angband-e2e", Force: ptr.To(true)})
	return err
}

// --- pods ---

// agentOpts: how an agent pod presents its credentials (the spike's render-agent-pod.sh).
type agentOpts struct {
	anthropicFederated bool   // ANTHROPIC_AUTH_TOKEN = the federated placeholder (else ANTHROPIC_API_KEY)
	github             string // the GitHub placeholder (default ANGBAND_PH_GITHUB_TOKEN)
	noLabel            bool   // no angband.io/agent label (an unknown caller)
	image              string // another image than the agent's (the JDK of TestJavaTrust)
}

// agent makes sure an agent pod exists and is ready, and returns its name.
func (e *env) agent(t *testing.T, name, grant string, o agentOpts) string {
	t.Helper()
	if !probeOK && !*ignoreProbe {
		t.Fatal("the NetworkPolicy probe didn't pass (TestNetworkPolicyProbe runs first; -run must include it)")
	}
	ctx := bg(t)
	if p, err := e.kc.CoreV1().Pods(e.ns).Get(ctx, name, metav1.GetOptions{}); err == nil && p.DeletionTimestamp == nil {
		e.waitReady(t, name)
		return name
	}
	pod := e.agentPod(t, name, grant, o)
	if _, err := e.kc.CoreV1().Pods(e.ns).Create(ctx, pod, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("pod %s: %v", name, err)
	}
	e.waitReady(t, name)
	return name
}

// agentPod is the test agent pod (the spike's render-agent-pod.sh): placeholders only, the gateway for every
// provider host, Angband's CA, no service account token.
func (e *env) agentPod(t *testing.T, name, grant string, o agentOpts) *corev1.Pod {
	t.Helper()
	gw, err := e.kc.CoreV1().Services(e.egress).Get(bg(t), "angband-egress", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("gateway Service: %v", err)
	}
	gh := firstNonEmpty(o.github, "ANGBAND_PH_GITHUB_TOKEN")
	anth := corev1.EnvVar{Name: "ANTHROPIC_API_KEY", Value: "ANGBAND_PH_ANTHROPIC_API_KEY"}
	if o.anthropicFederated {
		anth = corev1.EnvVar{Name: "ANTHROPIC_AUTH_TOKEN", Value: "ANGBAND_PH_ANTHROPIC_FEDERATED"}
	}
	labels := map[string]string{"app": "angband-agent", "angband.io/agent": grant}
	if o.noLabel {
		delete(labels, "angband.io/agent")
	}
	env := []corev1.EnvVar{
		{Name: "HOME", Value: "/home/agent"},
		{Name: "SSL_CERT_FILE", Value: "/etc/angband/ca.crt"}, {Name: "CURL_CA_BUNDLE", Value: "/etc/angband/ca.crt"},
		{Name: "GIT_SSL_CAINFO", Value: "/etc/angband/ca.crt"},
		{Name: "GITHUB_TOKEN", Value: gh}, {Name: "GH_TOKEN", Value: gh},
		{Name: "GH_NO_UPDATE_NOTIFIER", Value: "1"}, {Name: "GH_PROMPT_DISABLED", Value: "1"},
		{Name: "GIT_CONFIG_COUNT", Value: "1"}, {Name: "GIT_CONFIG_KEY_0", Value: "credential.helper"},
		{Name: "GIT_CONFIG_VALUE_0", Value: `!f() { echo username=x-access-token; echo "password=$GITHUB_TOKEN"; }; f`},
		anth,
		{Name: "NODE_OPTIONS", Value: "--use-openssl-ca"}, {Name: "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", Value: "1"},
		{Name: "JAVA_TOOL_OPTIONS", Value: "-Djavax.net.ssl.trustStore=/etc/angband/ca.p12 -Djavax.net.ssl.trustStoreType=PKCS12"}, // as internal/agent
		{Name: "DISABLE_AUTOUPDATER", Value: "1"}, {Name: "USE_BUILTIN_RIPGREP", Value: "0"},
		{Name: "GIT_AUTHOR_NAME", Value: "angband-e2e"}, {Name: "GIT_AUTHOR_EMAIL", Value: "angband-e2e@users.noreply.github.com"},
		{Name: "GIT_COMMITTER_NAME", Value: "angband-e2e"}, {Name: "GIT_COMMITTER_EMAIL", Value: "angband-e2e@users.noreply.github.com"},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: e.ns, Labels: labels},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: ptr.To(false),
			EnableServiceLinks:           ptr.To(false),
			HostAliases: []corev1.HostAlias{{IP: gw.Spec.ClusterIP,
				Hostnames: []string{"github.com", "api.github.com", "httpbin.org", "expired.badssl.com", "api.anthropic.com",
					"repo1.maven.org", "repo.maven.apache.org", "repo.scala-sbt.org", "mirror.angband-e2e.test"}}},
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To[int64](10001),
				RunAsGroup: ptr.To[int64](10001), FSGroup: ptr.To[int64](10001),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
			TerminationGracePeriodSeconds: ptr.To[int64](2),
			Containers: []corev1.Container{{
				Name: "agent", Image: firstNonEmpty(o.image, e.agentImage), ImagePullPolicy: corev1.PullNever, Env: env,
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false), ReadOnlyRootFilesystem: ptr.To(true),
					Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
				VolumeMounts: []corev1.VolumeMount{{Name: "ca", MountPath: "/etc/angband", ReadOnly: true},
					{Name: "home", MountPath: "/home/agent"}, {Name: "tmp", MountPath: "/tmp"}},
			}},
			Volumes: []corev1.Volume{
				{Name: "ca", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "angband-ca"}}}},
				{Name: "home", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
			},
		},
	}
	if o.image != "" { // not an agent image: its default command isn't a long sleep (the JDK's is jshell)
		pod.Spec.Containers[0].Command = []string{"sleep", "86400"}
	}
	return pod
}

func (e *env) waitReady(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		p, err := e.kc.CoreV1().Pods(e.ns).Get(bg(t), name, metav1.GetOptions{})
		if err == nil {
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
					return
				}
			}
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("pod %s not ready after 2 minutes", name)
}

// podIP returns a pod's IP.
func (e *env) podIP(t *testing.T, ns, name string) string {
	t.Helper()
	p, err := e.kc.CoreV1().Pods(ns).Get(bg(t), name, metav1.GetOptions{})
	if err != nil || p.Status.PodIP == "" {
		t.Fatalf("pod %s/%s IP: %v", ns, name, err)
	}
	return p.Status.PodIP
}

// --- exec ---

// result is a command run in a pod.
type result struct {
	stdout, stderr string
	exit           int
}

// exec runs a command in a pod's first container (client-go, no kubectl). A non-zero exit is not an error.
func (e *env) exec(t *testing.T, ns, pod string, cmd ...string) result {
	t.Helper()
	return e.execIn(t, ns, pod, "", cmd...)
}

// execIn runs a command in a given container ("" for the first).
func (e *env) execIn(t *testing.T, ns, pod, container string, cmd ...string) result {
	t.Helper()
	req := e.kc.CoreV1().RESTClient().Post().Resource("pods").Namespace(ns).Name(pod).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{Container: container, Command: cmd, Stdout: true, Stderr: true}, scheme.ParameterCodec)
	ex, err := remotecommand.NewSPDYExecutor(e.cfg, "POST", req.URL())
	if err != nil {
		t.Fatalf("exec %s: %v", pod, err)
	}
	var out, errb bytes.Buffer
	// Not cancelled with the test: cleanups run commands too (after bg(t) is done).
	ctx, cancel := context.WithTimeout(bg(t), 3*time.Minute)
	defer cancel()
	err = ex.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &out, Stderr: &errb})
	r := result{stdout: out.String(), stderr: errb.String()}
	var ee utilexec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		r.exit = ee.ExitStatus()
	default:
		t.Fatalf("exec %s %v: %v", pod, cmd, err)
	}
	return r
}

// sh runs a shell script in an agent pod. Variables like $GITHUB_TOKEN expand inside the pod, where they hold
// only placeholders.
func (e *env) sh(t *testing.T, pod, script string) result {
	t.Helper()
	return e.exec(t, e.ns, pod, "sh", "-c", script)
}

// shIn runs a shell script in a pod of another agents' namespace (a user's).
func (e *env) shIn(t *testing.T, ns, pod, script string) result {
	t.Helper()
	return e.exec(t, ns, pod, "sh", "-c", script)
}

// http is a curl from an agent pod: the status, the body, and curl's exit code.
type http struct {
	code int
	body string
	exit int
	at   time.Time
}

// curl runs `curl <args>` (shell text, expanded in the pod) and returns status, body and exit code.
func (e *env) curl(t *testing.T, pod, args string) http {
	t.Helper()
	return e.curlIn(t, e.ns, pod, args)
}

// curlIn is curl from an agent pod of a given namespace.
func (e *env) curlIn(t *testing.T, ns, pod, args string) http {
	t.Helper()
	at := time.Now()
	r := e.shIn(t, ns, pod, `curl -s -m 15 -w '\n%{http_code}' `+args)
	body, code, _ := strings.Cut(reverse(r.stdout), "\n")
	h := http{body: reverse(code), exit: r.exit, at: at}
	h.code, _ = strconv.Atoi(strings.TrimSpace(reverse(body)))
	return h
}

func reverse(s string) string {
	b := []rune(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

// --- logs ---

// logs returns the logs of every pod with this label since a time (every pod: right after a restart, a
// Deployment's logs may come from the old one).
func (e *env) logs(t *testing.T, ns, selector string, since time.Time) string {
	t.Helper()
	pods, err := e.kc.CoreV1().Pods(ns).List(bg(t), metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		t.Fatalf("pods %s: %v", selector, err)
	}
	var all strings.Builder
	st := metav1.NewTime(since.Add(-2 * time.Second))
	for _, p := range pods.Items {
		opts := &corev1.PodLogOptions{SinceTime: &st}
		if since.IsZero() {
			opts.SinceTime = nil
		}
		b, err := e.kc.CoreV1().Pods(ns).GetLogs(p.Name, opts).DoRaw(bg(t))
		if err == nil {
			all.Write(b)
		}
	}
	return all.String()
}

// authzLogs is angband-authz's records since a time. The API's sinceTime is padded (clock skew), so the records
// are filtered again by their own time, with a small margin: a padded window once handed T36 the deny of the check
// just before it.
func (e *env) authzLogs(t *testing.T, since time.Time) []LogLine {
	all := ParseLogs(e.logs(t, e.egress, "app=angband-authz", since))
	if since.IsZero() {
		return all
	}
	return slices.DeleteFunc(all, func(l LogLine) bool {
		at, err := time.Parse(time.RFC3339Nano, l.Str("time"))
		return err == nil && at.Before(since.Add(-250*time.Millisecond))
	})
}

func (e *env) gatewayLogs(t *testing.T, since time.Time) string {
	return e.logs(t, e.egress, "istio=angband-egress", since)
}

// waitLog polls until match finds a line in angband-authz's logs since a time (logs arrive asynchronously).
func (e *env) waitLog(t *testing.T, since time.Time, match func(LogLine) bool) (LogLine, bool) {
	t.Helper()
	for i := 0; i < 20; i++ {
		for _, l := range e.authzLogs(t, since) {
			if match(l) {
				return l, true
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return nil, false
}

// expectDeny: a 403 whose body is angband-authz's, with this reason, and the matching deny in its log for this
// agent (rules 3 and 6). It returns the log line.
func (e *env) expectDeny(t *testing.T, h http, agent, reason string) LogLine {
	t.Helper()
	got, ours := DenyReason(h.body)
	if h.code != 403 || !ours || !strings.Contains(got, reason) {
		t.Fatalf("want angband-authz's 403 %q, got %d %q", reason, h.code, trunc(h.body, 200))
	}
	l, ok := e.waitLog(t, h.at, func(l LogLine) bool {
		return l.Str("msg") == "deny" && l.Str("agent") == agent && strings.Contains(l.Str("reason"), reason)
	})
	if !ok {
		t.Fatalf("no deny %q for agent %q in angband-authz's log", reason, agent)
	}
	return l
}

// redactor redacts test output (trunc).
var redactor *Detector

func (e *env) detectorFiles() map[string]string {
	return map[string]string{
		"GITHUB_TOKEN":      filepath.Join(e.creds, "github-token"),
		"ANTHROPIC_API_KEY": filepath.Join(e.creds, "anthropic-api-key"),
		"GITHUB_APP_KEY":    filepath.Join(e.creds, "github-app.pem"),
		"E2E_MIRROR_READ":   filepath.Join(e.creds, "mirror-read"), // stage 1 only: the fake manager's injected account
		// stage 1 only: the users' own subscriptions (personal values, 7g step 3)
		"CLAUDE_OAUTH_ALICE": filepath.Join(e.creds, "claude-oauth-alice"),
		"CLAUDE_OAUTH_BOB":   filepath.Join(e.creds, "claude-oauth-bob"),
	}
}

// storeOnly are values that are in the secret store and nowhere else on this machine: a person's Claude
// subscription token never goes to a file (plans/claude-subscription.md, decision 3). Stage 2 has no local file for
// them, so the detector takes them from the cluster's Secret; stage 1's are made up by setup.sh, in a file.
var storeOnly = map[string]string{"CLAUDE_OAUTH": "claude-oauth"}

// newDetector: the values loaded in the cluster, from the local credential files, and the store-only ones without
// a file from angband-real-secrets.
func (e *env) newDetector(ctx context.Context) (*Detector, error) {
	files := e.detectorFiles()
	missing := false
	for k, f := range storeOnly {
		files[k] = filepath.Join(e.creds, f)
		if _, err := os.Stat(files[k]); err != nil {
			missing = true
		}
	}
	d, err := NewDetector(files)
	if err != nil || !missing {
		return d, err
	}
	s, err := e.kc.CoreV1().Secrets(e.egress).Get(ctx, "angband-real-secrets", metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("leak detector: the store-only values: %w", err)
	}
	for k, f := range storeOnly {
		if _, err := os.Stat(filepath.Join(e.creds, f)); err == nil {
			continue
		}
		if v, ok := s.Data[k]; ok {
			if err := d.AddValue(k, v); err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}

// detector reads the values loaded in the cluster (newDetector).
func (e *env) detector(t *testing.T) *Detector {
	t.Helper()
	d, err := e.newDetector(bg(t))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// trunc shortens text for a message, after redacting every known value (stage 2: real ones): every body,
// output or log excerpt a test prints goes through it.
func trunc(s string, n int) string {
	if redactor != nil {
		s = redactor.Redact(s)
	}
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func must(t *testing.T, what, s string) string {
	t.Helper()
	v, err := Evidence(what, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// bg is the context for cluster calls: not cancelled with the test, because cleanups make calls too (they run
// after t.Context() is done). Every call has its own timeout from client-go's defaults or the caller.
func bg(t testing.TB) context.Context { return context.WithoutCancel(t.Context()) }

// argoApp is the Application that deploys the chart (deploy/argocd/applications.yaml).
var argoApp = struct {
	gvr             schema.GroupVersionResource
	namespace, name string
}{schema.GroupVersionResource{Group: "argoproj.io", Version: "v1alpha1", Resource: "applications"}, "argocd", "angband"}

// autoSyncPaused refuses a cluster where ArgoCD would sync the chart during the run. No ArgoCD, or no such
// Application (stage 1's kind cluster), is fine.
func autoSyncPaused(ctx context.Context, dyn dynamic.Interface) error {
	app, err := dyn.Resource(argoApp.gvr).Namespace(argoApp.namespace).Get(ctx, argoApp.name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("ArgoCD's Application %s/%s (is its auto-sync paused?): %w", argoApp.namespace, argoApp.name, err)
	}
	if auto, found, _ := unstructured.NestedFieldNoCopy(app.Object, "spec", "syncPolicy", "automated"); found && auto != nil {
		return fmt.Errorf("ArgoCD's Application %s/%s syncs automatically: its self-heal would undo the tests' changes mid-run "+
			"(NetworkPolicies removed for a control come back). Pause it first:\n"+
			"  kubectl -n %s patch application %s --type merge -p '{\"spec\":{\"syncPolicy\":{\"automated\":null}}}'\n"+
			"and afterwards, put it back: scripts/render-argocd.sh <env> | kubectl apply -f -",
			argoApp.namespace, argoApp.name, argoApp.namespace, argoApp.name)
	}
	return nil
}
