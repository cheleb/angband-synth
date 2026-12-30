package agent

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The agent image contract (docs/guide/10-agent-images.md): what an agent image must provide for the pod this
// package builds. An image declares the version it follows in ContractFile; up refuses one it doesn't support.
const (
	// ContractFile holds the version, alone. Not under /etc/angband: the pod mounts the CA over that directory.
	ContractFile = "/usr/share/angband/contract"
	// ContractLabel is the same version as an OCI label, for people and registries (the CLI reads the file).
	ContractLabel = "io.angband.contract"
)

// ContractVersions are the contract versions this package supports.
var ContractVersions = []int{1, 2}

// Result is one rule of the contract, checked in a running agent.
type Result struct {
	Rule   string
	OK     bool
	Detail string
}

// Contract reads the contract version the agent's image declares. It returns an error that says what to do if the
// image declares none, or one this package doesn't support.
func (c *Client) Contract(ctx context.Context, name string) (int, error) {
	r, err := c.contractResult(ctx, name)
	if err != nil {
		return 0, err
	}
	if !r.OK {
		return 0, refuse(Refused, "agent %s: its image %s: run `angband check %s` for every rule, `angband down %s` to remove it",
			name, r.Detail, name, name)
	}
	v, _ := strconv.Atoi(r.Detail[len("version "):])
	return v, nil
}

func (c *Client) contractResult(ctx context.Context, name string) (Result, error) {
	var out, errb strings.Builder
	code, err := c.Exec(ctx, name, ExecOptions{Command: []string{"sh", "-c", `{ read -r v || [ -n "$v" ]; } < "$0" && printf "%s" "$v"`, ContractFile}, NoWorkdir: true, Stdout: &out, Stderr: &errb})
	if err != nil {
		return Result{}, err
	}
	return contractVersion(code, out.String()), nil
}

// contractVersion judges the contract file's content (cat's exit code and output).
func contractVersion(code int, content string) Result {
	r := Result{Rule: "contract"}
	if code != 0 {
		r.Detail = "declares no agent image contract (no readable " + ContractFile + ")"
		return r
	}
	s := strings.TrimSpace(content)
	v, err := strconv.Atoi(s)
	if err != nil {
		r.Detail = fmt.Sprintf("declares an unreadable contract version %q (%s)", trunc(s, 20), ContractFile)
		return r
	}
	if !slices.Contains(ContractVersions, v) {
		r.Detail = fmt.Sprintf("follows contract version %d; this angband supports %s: upgrade angband, or use an image for a supported version",
			v, joinInts(ContractVersions))
		return r
	}
	r.OK, r.Detail = true, "version "+s
	return r
}

// Check runs the contract's rules in a running agent: the declared version, then the probes. One result per rule.
func (c *Client) Check(ctx context.Context, name string) ([]Result, error) {
	cfg, err := LoadConfig(ctx, c.KC, c.Dyn, c.Namespace)
	if err != nil {
		return nil, err
	}
	set, err := c.KC.AppsV1().StatefulSets(c.Namespace).Get(ctx, StatefulSetName(name), metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("agent %s: %w", name, err)
	}
	owner, repo, _ := strings.Cut(set.Annotations[AnnotationRepo], "/")
	spec := Spec{Owner: owner, Repo: repo}
	first, err := c.contractResult(ctx, name)
	if err != nil {
		return nil, err
	}
	gh := ""
	if slices.Contains(cfg.Hosts, "api.github.com") {
		gh = "gh"
	}
	var out, errb strings.Builder
	code, err := c.Exec(ctx, name, ExecOptions{
		Command:   []string{"sh", "-c", probes, "sh", strings.TrimSuffix(cfg.Forge, "/") + "/", CloneURL(cfg, spec), gh},
		NoWorkdir: true, Stdout: &out, Stderr: &errb})
	if err != nil {
		return nil, err
	}
	results, perr := parseProbes(out.String())
	if code != 0 || perr != nil {
		return nil, fmt.Errorf("agent %s: the contract's probes didn't run (exit %d, %v): %s", name, code, perr, trunc(strings.TrimSpace(errb.String()), 300))
	}
	head := []Result{first}
	if first.OK {
		v, _ := strconv.Atoi(first.Detail[len("version "):])
		if r, ok, err := c.checkHarness(ctx, name, v); err != nil {
			return nil, err
		} else if ok {
			head = append(head, r)
		}
	}
	return append(head, results...), nil
}

// parseProbes reads the probes' output: one "PASS|FAIL <tab> rule <tab> detail" line per rule.
func parseProbes(out string) ([]Result, error) {
	var rs []Result
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimRight(line, "\n"), "\t", 3)
		if len(f) != 3 || (f[0] != "PASS" && f[0] != "FAIL") || f[1] == "" {
			return nil, fmt.Errorf("unexpected line %q", trunc(line, 100))
		}
		rs = append(rs, Result{Rule: f[1], OK: f[0] == "PASS", Detail: f[2]})
	}
	if len(rs) == 0 {
		return nil, fmt.Errorf("no result")
	}
	return rs, nil
}

// probes checks the contract's rules from inside the agent, with sh and the image's own tools only. Arguments: an
// HTTPS URL behind the gateway ($1), the agent's clone URL ($2), "gh" if gh can reach its API host ($3).
//
// Trust: each HTTPS client found must succeed with the mounted CA, and fail when the environment names an empty
// bundle. The second half proves it takes the CA from the environment: a client using a bundle of its own, or the
// system's, fails the first half (the gateway's certificates come from Angband's CA alone). HTTP errors don't count:
// the probes hold no credentials, and the TLS handshake is what's judged.
const probes = `
url=$1 repo=$2 gh=$3
say() { printf '%s\t%s\t%s\n' "$1" "$2" "$3"; }
empty=$(mktemp) || { say FAIL writable "/tmp: can't create a file"; exit 0; }
trap 'rm -f "$empty" "$empty.a" "$empty.b"' EXIT

u=$(id -u) g=$(id -g)
if [ "$u" = 10001 ] && [ "$g" = 10001 ]; then say PASS user "uid 10001, gid 10001"; else say FAIL user "uid $u, gid $g (want 10001, 10001)"; fi

missing=
for t in sh mkdir sleep git; do command -v "$t" >/dev/null 2>&1 || missing="$missing $t"; done
if [ -z "$missing" ]; then say PASS tools "sh, mkdir, sleep, git"; else say FAIL tools "missing:$missing"; fi

for d in "$HOME" /tmp; do
  if touch "$d/.angband-check" 2>/dev/null && rm -f "$d/.angband-check"; then say PASS writable "$d"; else say FAIL writable "$d is not writable"; fi
done

# classify <exit code> <stderr file>: ok (the handshake completed; an HTTP error still counts), refused (a TLS
# error), or unreachable (no connection at all, so trust couldn't be judged).
classify() {
  if [ "$1" = 0 ]; then echo ok; return; fi
  if grep -Eqi 'ssl|tls|x509|certificate|self.signed|unable_to_|cert_' "$2"; then echo refused; return; fi
  if grep -Eqi 'resolve|no such host|unknownhost|enotfound|eai_again|connection refused|econnrefused|timed? ?out|etimedout|could not connect|failed to connect|unreachable' "$2"; then echo unreachable; return; fi
  echo ok
}
# probe <client> <command…>: the command with the mounted CA, then with an empty bundle in every CA variable.
probe() {
  name=$1; shift
  "$@" >/dev/null 2>"$empty.a"; a=$(classify $? "$empty.a")
  SSL_CERT_FILE=$empty CURL_CA_BUNDLE=$empty GIT_SSL_CAINFO=$empty JAVA_TOOL_OPTIONS= "$@" >/dev/null 2>"$empty.b"; b=$(classify $? "$empty.b")
  ea=$(tr '\n' ' ' < "$empty.a" | head -c 200) eb=$(tr '\n' ' ' < "$empty.b" | head -c 200)
  case "$a/$b" in
    ok/refused)    say PASS "trust: $name" "the mounted CA, from the environment" ;;
    refused/*)     say FAIL "trust: $name" "doesn't trust the mounted CA: $ea" ;;
    unreachable/*) say FAIL "trust: $name" "couldn't reach the gateway to judge: $ea" ;;
    ok/ok)         say FAIL "trust: $name" "still connects with an empty bundle: it doesn't take the CA from the environment" ;;
    *)             say FAIL "trust: $name" "couldn't reach the gateway to judge (empty bundle): $eb" ;;
  esac
}

command -v curl >/dev/null 2>&1 && probe curl curl -s -S -o /dev/null -m 15 "$url"
command -v git >/dev/null 2>&1 &&
  probe git env GIT_TERMINAL_PROMPT=0 git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=15 ls-remote "$repo"
[ -n "$gh" ] && command -v gh >/dev/null 2>&1 && probe gh env GH_TOKEN="${GH_TOKEN:-angband-check}" timeout 20 gh api /zen
command -v node >/dev/null 2>&1 && probe node node -e \
  'fetch(process.argv[1]).then(() => process.exit(0), e => { console.error(String(e.cause && e.cause.code || e)); process.exit(1) })' "$url"
# Java, if the image has a JDK (the probe is a source file: a JRE alone can't compile it, and isn't probed). Without
# JAVA_TOOL_OPTIONS it uses the JDK's own trust store, which the gateway's certificates never chain to.
if command -v java >/dev/null 2>&1 && java --list-modules 2>/dev/null | grep -q '^jdk.compiler@'; then
  jdir=$(mktemp -d) && cat > "$jdir/Probe.java" <<'JAVA'
public class Probe {
  public static void main(String[] a) throws Exception {
    var c = (javax.net.ssl.HttpsURLConnection) java.net.URI.create(a[0]).toURL().openConnection();
    c.setConnectTimeout(15000); c.setReadTimeout(15000); c.connect(); c.disconnect();
  }
}
JAVA
  probe java java "$jdir/Probe.java" "$url"
  rm -rf "$jdir"
fi
exit 0
`

func joinInts(v []int) string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
