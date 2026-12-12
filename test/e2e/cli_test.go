//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/apiclient"
)

// The CLI as users run it (phase 6): the built binary, with a kubeconfig holding only what the chart's Roles give.

var (
	cliOnce sync.Once
	cliBin  string
	cliErr  error
)

// angbandBin builds cmd/angband once per run.
func angbandBin(t *testing.T) string {
	t.Helper()
	cliOnce.Do(func() {
		dir, err := os.MkdirTemp("", "angband-e2e-cli")
		if err != nil {
			cliErr = err
			return
		}
		cliBin = filepath.Join(dir, "angband")
		out, err := exec.Command("go", "build", "-o", cliBin, "../../cmd/angband").CombinedOutput()
		if err != nil {
			cliErr = fmt.Errorf("go build ./cmd/angband: %v: %s", err, out)
		}
	})
	if cliErr != nil {
		t.Fatal(cliErr)
	}
	return cliBin
}

// user is someone running the CLI: a ServiceAccount, bound (or not) to the chart's two Roles, and a kubeconfig
// with a short-lived token for it (mode 600, in the test's temporary directory). With a login (apiUser), the CLI goes
// through angband-api, as the GitHub account the user logged in with; a kubectl flag still takes the kubeconfig's way.
type user struct{ name, kubeconfig, login, ns string }

// newUser makes the ServiceAccount, an admin's way in (the kubeconfig); roles binds angband-agent-operator (agents' namespace) and angband-agent-logs
// (egress namespace: the gateway's address) to it. Everything goes with top's cleanups.
func newUser(t, top *testing.T, name string, roles bool) user {
	t.Helper()
	ctx := bg(t)
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: E.ns}}
	if _, err := E.kc.CoreV1().ServiceAccounts(E.ns).Create(ctx, sa, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	top.Cleanup(func() { _ = E.kc.CoreV1().ServiceAccounts(E.ns).Delete(bg(top), name, metav1.DeleteOptions{}) })
	if roles {
		for ns, role := range map[string]string{E.ns: "angband-agent-operator", E.egress: "angband-agent-logs"} {
			rb := &rbacv1.RoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: name + "-" + role, Namespace: ns},
				RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: role},
				Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: E.ns}},
			}
			if _, err := E.kc.RbacV1().RoleBindings(ns).Create(ctx, rb, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				t.Fatal(err)
			}
			top.Cleanup(func() { _ = E.kc.RbacV1().RoleBindings(ns).Delete(bg(top), rb.Name, metav1.DeleteOptions{}) })
		}
	}
	// The context names the agents' namespace, as a user's would: the CLI takes it from there.
	return user{name: name, kubeconfig: kubeconfigFor(t, top, name, E.ns), ns: E.ns}
}

// kubeconfigFor writes a kubeconfig for the ServiceAccount name (in the shared agents' namespace), with a short-lived
// token, whose context names namespace.
func kubeconfigFor(t, top *testing.T, name, namespace string) string {
	t.Helper()
	ctx := bg(t)
	tok, err := E.kc.CoreV1().ServiceAccounts(E.ns).CreateToken(ctx, name, &authnv1.TokenRequest{
		Spec: authnv1.TokenRequestSpec{ExpirationSeconds: ptr.To[int64](3600)}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ca := E.cfg.CAData
	if len(ca) == 0 && E.cfg.CAFile != "" {
		if ca, err = os.ReadFile(E.cfg.CAFile); err != nil {
			t.Fatal(err)
		}
	}
	cfg := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: %[1]s
clusters: [{name: e2e, cluster: {server: %[2]q, certificate-authority-data: %[3]s}}]
users: [{name: %[1]s, user: {token: %[4]q}}]
contexts: [{name: %[1]s, context: {cluster: e2e, user: %[1]s, namespace: %[5]s}}]
`, name, E.cfg.Host, base64.StdEncoding.EncodeToString(ca), tok.Status.Token, namespace)
	f := filepath.Join(top.TempDir(), name+".kubeconfig")
	if err := os.WriteFile(f, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// cliResult is a run of the CLI.
type cliResult struct {
	code           int
	stdout, stderr string
}

// run runs the CLI as the user, with stdin (empty: no answer to a question). Its output is redacted like every
// other test output. Through the API, a command that only reads is run again once if the connection broke: the
// tests' port-forward to the ingress gateway resets a connection now and then after a WebSocket (client-go's, not
// Angband's: docs/learnings.md §41), and the request in flight then gets an EOF. A command that changes something is
// never run again: the server may have done it.
func (u user) run(t *testing.T, stdin string, args ...string) cliResult {
	t.Helper()
	r := u.run1(t, stdin, args...)
	if u.login != "" && r.code != 0 && readOnly(args) && transportBroke(r.stderr) {
		t.Logf("angband %v: the port-forward broke (%s): once more", args, trunc(r.stderr, 200))
		r = u.run1(t, stdin, args...)
	}
	return r
}

// readOnly says whether a command line only reads (its command is the first argument that isn't a flag).
func readOnly(args []string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return slices.Contains([]string{"logs", "status", "runs", "output", "check"}, a)
		}
	}
	return false
}

func transportBroke(stderr string) bool {
	return strings.Contains(stderr, "unexpected EOF") || strings.Contains(stderr, "connection reset by peer")
}

func (u user) run1(t *testing.T, stdin string, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// Without a login, the kubeconfig's way: an admin's, asked for with a kubectl flag (phase 8, decision 14).
	login := u.login
	if login == "" {
		login = filepath.Join(t.TempDir(), "no-login.json") // never the developer's own login
		args = append([]string{"--kubeconfig", u.kubeconfig}, args...)
	}
	cmd := exec.CommandContext(ctx, angbandBin(t), args...)
	// Its own kubeconfig only: never the tests' admin one.
	cmd.Env = append(os.Environ(), "KUBECONFIG="+u.kubeconfig, apiclient.LoginEnv+"="+login)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	r := cliResult{stdout: out.String(), stderr: errb.String()}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		r.code = ee.ExitCode()
	default:
		t.Fatalf("angband %v: %v", args, err)
	}
	return r
}

func (r cliResult) String() string {
	return fmt.Sprintf("exit %d, stdout %q, stderr %q", r.code, trunc(r.stdout, 300), trunc(r.stderr, 300))
}

// cliChecks are the CLI's own checks (phase 6), run while both repository agents are up.
func cliChecks(t, top *testing.T, op user, repo, other string) {
	owner := strings.Split(E.repo, "/")[0]

	t.Run("T80 without the Roles, up is refused and creates nothing", func(t *testing.T) {
		nobody := newUser(t, top, "angband-e2e-nobody", false)
		r := nobody.run(t, "", "up", owner+"/"+repo, "--name", "t80")
		if r.code != 1 || !strings.Contains(r.stderr, "forbidden") {
			t.Fatalf("want a refusal by the API server: %s", r)
		}
		if E.accepted(t, "t80") != "missing" {
			t.Fatal("a grant t80 exists")
		}
		if _, err := E.kc.AppsV1().StatefulSets(E.ns).Get(bg(t), "agent-t80", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("agent-t80: %v", err)
		}
		// The control is T63: the same command with the Roles starts an agent.
	})

	t.Run("T81 logs shows the agent's decisions, and only its", func(t *testing.T) {
		t0 := time.Now()
		// Each agent its own path: the API's decisions don't name the agent, so the path tells them apart.
		for a, path := range map[string]string{repo: "/zen", other: "/octocat"} {
			if r := op.run(t, "", "exec", a, "-T", "--", "sh", "-c", `curl -s -o /dev/null -m 20 -H "Authorization: token $GH_TOKEN" https://api.github.com`+path+`?t81`); r.code != 0 {
				t.Fatalf("exec in %s: %s", a, r)
			}
		}
		var lines []string
		ok := eventually(30*time.Second, time.Second, func() bool {
			r := op.run(t, "", "logs", repo, "--since", fmt.Sprintf("%ds", int(time.Since(t0).Seconds())+5), "--json")
			lines = strings.Split(strings.TrimSpace(r.stdout), "\n")
			return r.code == 0 && strings.Contains(r.stdout, `"path":"/zen`)
		})
		if !ok {
			t.Fatalf("no /zen decision for %s in angband logs: %q", repo, trunc(strings.Join(lines, "\n"), 300))
		}
		for _, l := range lines {
			if strings.Contains(l, `"path":"/octocat`) || !strings.Contains(l, `"verdict":"`) {
				t.Fatalf("a decision for another agent, or not a decision: %s", trunc(l, 200))
			}
		}
		if r := op.run(t, "", "logs", repo, "--since", "1m"); r.code != 0 || !strings.Contains(r.stdout, "GET api.github.com/zen") {
			t.Fatalf("the one-line format: %s", r)
		}
	})

	t.Run("T82 exec returns the command's exit code and output", func(t *testing.T) {
		r := op.run(t, "", "exec", repo, "-T", "--", "sh", "-c", "pwd; echo err >&2; exit 7")
		if r.code != 7 || strings.TrimSpace(r.stdout) != "/workspace/"+repo || strings.TrimSpace(r.stderr) != "err" {
			t.Fatalf("want exit 7 in the clone, stderr apart: %s", r)
		}
		if r := op.run(t, "line\n", "exec", repo, "-T", "--", "cat"); r.stdout != "line\n" {
			t.Fatalf("stdin: %s", r)
		}
	})

	t.Run("T83 up again is harmless, and status shows both", func(t *testing.T) {
		before, err := E.kc.CoreV1().Pods(op.ns).Get(bg(t), agent.PodName(repo), metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if r := op.run(t, "", "up", owner+"/"+repo); r.code != 0 {
			t.Fatalf("second up: %s", r)
		}
		after, err := E.kc.CoreV1().Pods(op.ns).Get(bg(t), agent.PodName(repo), metav1.GetOptions{})
		if err != nil || after.UID != before.UID {
			t.Fatalf("the agent's pod was replaced (%v)", err)
		}
		r := op.run(t, "", "status")
		for _, a := range []string{repo, other} {
			if !regexpLine(r.stdout, `^`+a+`\s+`+owner+`/`+a+`\s+Ready\s+Accepted\s`) {
				t.Fatalf("status of %s: %s", a, r)
			}
		}
	})

	t.Run("T84 down without a yes deletes nothing", func(t *testing.T) {
		r := op.run(t, "", "down", repo)
		if r.code != 1 || !strings.Contains(r.stderr, "nothing deleted") || !strings.Contains(r.stderr, "angband-api https://"+apiName+", as "+op.name) {
			t.Fatalf("want a question, where the change would go, and a refusal: %s", r)
		}
		if _, err := E.kc.AppsV1().StatefulSets(op.ns).Get(bg(t), agent.StatefulSetName(repo), metav1.GetOptions{}); err != nil {
			t.Fatalf("the agent is gone: %v", err)
		}
	})

	t.Run("T85 a name belongs to one repository", func(t *testing.T) {
		r := op.run(t, "", "up", owner+"/"+other, "--name", repo)
		if r.code != 1 || !strings.Contains(r.stderr, "already exists, for "+owner+"/"+repo) {
			t.Fatalf("%s", r)
		}
	})

	t.Run("T86 extend moves the grant's expiry", func(t *testing.T) {
		if r := op.run(t, "", "extend", repo, "--ttl", "2h"); r.code != 0 {
			t.Fatalf("%s", r)
		}
		u, err := E.dyn.Resource(agentGrantGVR).Namespace(op.ns).Get(bg(t), repo, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		e, _, _ := unstructured.NestedString(u.Object, "spec", "expiresAt")
		at, err := time.Parse(time.RFC3339, e)
		if err != nil || at.Before(time.Now().Add(110*time.Minute)) || at.After(time.Now().Add(2*time.Hour+time.Minute)) {
			t.Fatalf("expiresAt %q (want about 2 hours from now)", e)
		}
	})

	t.Run("T87 check: the agent's image follows the contract", func(t *testing.T) {
		r := op.run(t, "", "check", repo)
		if r.code != 0 || failRows(r.stdout) != nil || !strings.Contains(r.stdout, "follows the agent image contract") {
			t.Fatalf("%s", r)
		}
		for _, rule := range []string{"contract", "user", "tools", "writable", "trust: curl", "trust: git", "trust: gh"} {
			if !regexpLine(r.stdout, `^`+regexp.QuoteMeta(rule)+`\s+pass\s`) {
				t.Errorf("no passing %q rule: %s", rule, r)
			}
		}
	})

	// The negative controls of T87: images/agent's broken-* targets, one rule broken each (deploy/values/e2e.yaml).
	// Each must fail on its own rule and no other; an image without a supported contract isn't cloned into.
	t.Run("T88 check and up catch a broken image, on the right rule", func(t *testing.T) {
		if E.real {
			t.Skip("stage 1 only: the broken images are built for kind")
		}
		for _, c := range []struct{ profile, rule, upRefusal string }{
			{"broken-contract", "contract", "declares no agent image contract"},
			{"broken-version", "contract", "follows contract version 99"},
			{"broken-trust", "trust: curl", ""},
		} {
			t.Run(c.profile, func(t *testing.T) {
				name := "t88-" + strings.TrimPrefix(c.profile, "broken-")
				t.Cleanup(func() { agentDown(t, op.ns, name) }) // the tests' rights: a broken port-forward can't leave it behind
				up := op.run(t, "", "up", owner+"/"+repo, "--name", name, "--profile", c.profile, "--ttl", "10m")
				switch {
				case c.upRefusal != "" && (up.code != 1 || !strings.Contains(up.stderr, c.upRefusal) || !strings.Contains(up.stderr, "angband check "+name)):
					t.Fatalf("up: want a refusal (%q) pointing at check: %s", c.upRefusal, up)
				case c.upRefusal != "" && op.run(t, "", "exec", name, "-T", "--", "test", "-d", agent.WorkspaceDir+"/"+repo).code == 0:
					t.Fatal("up refused the image, but cloned the repository anyway")
				case c.upRefusal == "" && up.code != 0:
					t.Fatalf("up: %s", up)
				}
				r := op.run(t, "", "check", name)
				if got := failRows(r.stdout); r.code != 1 || len(got) != 1 || got[0] != c.rule {
					t.Fatalf("want exit 1 and exactly one failing rule, %q; got %v: %s", c.rule, got, r)
				}
			})
		}
	})
}

// failRows are the rules check reports as failed (its table: RULE, RESULT, DETAIL; rules may hold spaces).
func failRows(out string) []string {
	var rules []string
	for _, m := range regexp.MustCompile(`(?m)^(.+?)\s+FAIL\s`).FindAllStringSubmatch(out, -1) {
		rules = append(rules, m[1])
	}
	return rules
}

func regexpLine(s, re string) bool { return regexp.MustCompile(`(?m)` + re).MatchString(s) }

// bindRole binds a Role in a namespace to the user, until the test ends.
func (e *env) bindRole(t *testing.T, u user, ns, role string) {
	t.Helper()
	rb := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: u.name + "-" + role, Namespace: ns},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: role},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: u.name, Namespace: e.ns}},
	}
	if _, err := e.kc.RbacV1().RoleBindings(ns).Create(bg(t), rb, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.kc.RbacV1().RoleBindings(ns).Delete(bg(t), rb.Name, metav1.DeleteOptions{}) })
}
