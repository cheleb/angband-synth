//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func appPods(t *testing.T) (ro, rw string) {
	return E.agent(t, "agent-spike-5", "spike-5", agentOpts{github: "ANGBAND_PH_GITHUB_APP_RO"}),
		E.agent(t, "agent-spike-6", "spike-6", agentOpts{github: "ANGBAND_PH_GITHUB_APP_RW"})
}

// Phase 7: GitHub App installation tokens (T40–T49).
func TestPhase7(t *testing.T) {
	E.restartAuthz(t) // cold cache: T40 sees a real mint
	start := time.Now()
	ro, rw := appPods(t)
	pat := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	repo := "/repos/" + E.repo

	t.Run("T40 angband-authz mints a narrowed installation token", func(t *testing.T) {
		h := E.ghCode(t, ro, repo)
		l, ok := E.waitLogFor(t, start, 10*time.Second, minted("GITHUB_APP_RO"))
		if !ok {
			t.Fatalf("no mint (→ %d; last deny %v)", h.code, E.lastDeny(t, start, "spike-5"))
		}
		b, _ := json.Marshal(l)
		if s := string(b); !strings.Contains(s, `"repositories":["angband-spike"]`) || !strings.Contains(s, "contents:read") || strings.Contains(s, "ghs_") {
			t.Fatalf("mint log: %s", trunc(s, 500))
		}
		t.Logf("expires_in_s %v, permissions %v", l["expires_in_s"], l["permissions"])
	})
	t.Run("T41 the App token for the API and git", func(t *testing.T) {
		if c := E.ghCode(t, ro, repo).code; c != 200 {
			t.Fatalf("API → %d", c)
		}
		if r := E.sh(t, ro, "git ls-remote https://github.com/"+E.repo+" HEAD"); r.exit != 0 {
			t.Fatalf("ls-remote: %s", trunc(r.stderr, 200))
		}
		if r := E.sh(t, ro, "rm -rf /tmp/c41 && git clone -q --depth 1 https://github.com/"+E.repo+" /tmp/c41 && git -C /tmp/c41 log --oneline -1"); r.exit != 0 {
			t.Fatalf("clone: %s", trunc(r.stderr, 200))
		}
	})

	t.Run("T42 narrowed to one repository", func(t *testing.T) {
		other := "/repos/" + E.otherRepo()
		t.Cleanup(func() { E.restoreGrants(t) })
		// Control first: the same grant widened to both repos reads the other one.
		E.patchGrant(t, "spike-5", map[string]any{"scopes": map[string]any{"GITHUB_APP_RO": map[string]any{"repositories": []string{E.repo, E.full("angband-spike-other")}}}})
		if !eventually(15*time.Second, time.Second, func() bool { return E.ghCode(t, ro, other).code == 200 }) {
			t.Fatal("T42-: the widened token can't read the other repo: is the App installed on it?")
		}
		E.restoreGrants(t)
		if !eventually(15*time.Second, time.Second, func() bool { return E.ghCode(t, ro, other).code == 404 }) {
			t.Fatal("the narrowed token still reads the other repo")
		}
	})

	t.Run("T43 contents:read can't push, contents:write can", func(t *testing.T) {
		br := fmt.Sprintf("angband-t43-%d", time.Now().Unix())
		push := fmt.Sprintf(`rm -rf /tmp/c43 && git clone -q --depth 1 https://github.com/%s /tmp/c43 && cd /tmp/c43 && git checkout -q -b %s && date > t43.txt && git add t43.txt && git commit -qm t43 && git push -q origin %s 2>&1`, E.repo, br, br)
		r5, r6 := E.sh(t, ro, push), E.sh(t, rw, push)
		E.sh(t, rw, "cd /tmp/c43 && git push -q origin --delete "+br)
		if r5.exit == 0 || !strings.Contains(r5.stdout, "403") || r6.exit != 0 {
			t.Fatalf("read-only: exit %d %s | write: exit %d %s", r5.exit, trunc(r5.stdout, 150), r6.exit, trunc(r6.stdout, 150))
		}
	})
	t.Run("T44 the App's ceiling: no issues", func(t *testing.T) {
		h := E.curl(t, rw, `-X POST -H "Authorization: token $GH_TOKEN" -H "Accept: application/vnd.github+json" -d '{"title":"t44"}' https://api.github.com`+repo+"/issues")
		if h.code != 403 || !strings.Contains(h.body, "not accessible by integration") {
			t.Fatalf("→ %d %s", h.code, trunc(h.body, 200))
		}
	})
	t.Run("T46 both GitHub sources at once, each limited to its own", func(t *testing.T) {
		c1, c2 := E.ghCode(t, pat, repo).code, E.ghCode(t, ro, repo).code
		c3 := E.curl(t, ro, `-H "Authorization: token ANGBAND_PH_GITHUB_TOKEN" https://api.github.com`+repo).code
		c4 := E.curl(t, pat, `-H "Authorization: token ANGBAND_PH_GITHUB_APP_RO" https://api.github.com`+repo).code
		if got := fmt.Sprint(c1, c2, c3, c4); got != "200 200 403 403" {
			t.Fatalf("PAT, App, spike-5→PAT, spike-1→App = %s (want 200 200 403 403)", got)
		}
	})

	// T45 (renewal) is TestRenewal, with T34.

	// Since step 17 the installation is the first organization's GitHubInstallation: angband-authz checks it with
	// GitHub, refuses it, and its grants with it.
	t.Run("T47 an unknown installation fails closed", func(t *testing.T) {
		owner, _, _ := strings.Cut(E.repo, "/")
		restore := E.editInstallation(t, strings.ToLower(owner), map[string]any{"installationId": "1"})
		if got := E.installationAccepted(t, strings.ToLower(owner)); !strings.HasPrefix(got, "False/") {
			t.Fatalf("installation 1: %s, want refused", got)
		}
		var h http
		var l LogLine
		if !eventually(20*time.Second, time.Second, func() bool {
			h = E.ghCode(t, ro, repo)
			l = E.lastDeny(t, h.at, "spike-5")
			return h.code == 403 && l != nil && strings.Contains(l.Str("reason"), "not accepted (UnknownInstallation)")
		}) {
			t.Fatalf("→ %d, deny %v", h.code, l)
		}
		if E.gatewayLine(t, h.at, repo, "UAEX") == "" {
			t.Error("forwarded? no UAEX in the gateway's log")
		}
		restore()
		if !eventually(20*time.Second, time.Second, func() bool { return E.ghCode(t, ro, repo).code == 200 }) {
			t.Fatal("T47r: not 200 after the installation was restored")
		}
	})

	t.Run("T49 no installation token, App JWT, private key or value in the logs", func(t *testing.T) {
		logs := allLogs(t)
		if n := len(tokenLike.FindAllString(logs, -1)); n != 0 {
			t.Errorf("%d token-like strings", n)
		}
		if n, which := E.detector(t).Count(logs); n != 0 {
			t.Errorf("%d lines with %v", n, which)
		}
	})
}

// TestRenewal is T34 and T45: with angband-authz's token cache capped at 20 s, a federated and an App token are
// used every 10 s for 70 s. Each refresh is a new exchange (a fresh service account token, a new App JWT), and
// no request fails across them.
func TestRenewal(t *testing.T) {
	ro, _ := appPods(t)
	fed := fedPod(t)
	repo := "/repos/" + E.repo
	prev := E.authzEnv(t, map[string]string{"ANGBAND_MAX_TOKEN_CACHE": "20s"})
	t.Cleanup(func() { E.authzEnv(t, prev) })
	t0, fedFails, appFails := time.Now(), 0, 0
	for range 7 {
		if E.bearer(t, fed).code != 200 {
			fedFails++
		}
		if E.ghCode(t, ro, repo).code != 200 {
			appFails++
		}
		if E.sh(t, ro, "git ls-remote https://github.com/"+E.repo+" HEAD").exit != 0 {
			appFails++
		}
		time.Sleep(10 * time.Second)
	}
	t.Run("T34 federation: refresh with a fresh service account token", func(t *testing.T) {
		if n := E.count(t, t0, minted("ANTHROPIC_FEDERATED")); n < 3 || fedFails > 0 {
			t.Fatalf("%d exchanges, %d failed requests (want ≥ 3 and 0)", n, fedFails)
		}
	})
	t.Run("T45 the App: renewal, each mint with a new App JWT", func(t *testing.T) {
		if n := E.count(t, t0, minted("GITHUB_APP_RO")); n < 3 || appFails > 0 {
			t.Fatalf("%d mints, %d failed requests (want ≥ 3 and 0)", n, appFails)
		}
	})
}

// TestStoredKeysRemoved is T37b and T48: federation and the App need no stored key. With GITHUB_TOKEN and
// ANTHROPIC_API_KEY removed from angband-real-secrets, the federated and App placeholders still work, and the
// static ones are refused (credential unavailable). ESO would put the keys back at its next refresh, so the
// ExternalSecret's refresh is paused meanwhile. Stage 1 only: on OrbStack it would touch the real values.
func TestStoredKeysRemoved(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it rewrites angband-real-secrets (on OrbStack: by hand, T37_FULL/T48_FULL in the spike)")
	}
	ro, _ := appPods(t)
	fed := fedPod(t)
	pat := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	repo := "/repos/" + E.repo
	es := E.dyn.Resource(externalSecretGVR).Namespace(E.egress)
	secrets := E.kc.CoreV1().Secrets(E.egress)

	pause := func(interval string) {
		p := fmt.Sprintf(`{"spec":{"refreshInterval":%q}}`, interval)
		if _, err := es.Patch(bg(t), "angband-real-secrets", types.MergePatchType, []byte(p), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	u, err := es.Get(bg(t), "angband-real-secrets", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	interval := u.Object["spec"].(map[string]any)["refreshInterval"].(string)
	pause("0s")
	t.Cleanup(func() { pause(interval) })
	time.Sleep(2 * time.Second)

	s, err := secrets.Get(bg(t), "angband-real-secrets", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	saved := map[string][]byte{}
	for _, k := range []string{"GITHUB_TOKEN", "ANTHROPIC_API_KEY"} {
		saved[k] = s.Data[k]
		delete(s.Data, k)
	}
	changed := func(l LogLine) bool { return l.Str("msg") == "secret values changed" }
	t0 := time.Now()
	if _, err := secrets.Update(bg(t), s, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cur, err := secrets.Get(bg(t), "angband-real-secrets", metav1.GetOptions{})
		t1 := time.Now()
		if err == nil {
			if cur.Data == nil {
				cur.Data = map[string][]byte{}
			}
			for k, v := range saved {
				cur.Data[k] = v
			}
			_, err = secrets.Update(bg(t), cur, metav1.UpdateOptions{})
		}
		if err != nil {
			t.Errorf("angband-real-secrets not restored: %v", err)
		}
		// The kubelet swaps the files, every angband-authz replica polls them.
		if !E.waitAllAuthz(t, t1, 3*time.Minute, changed) || E.ghCode(t, pat, repo).code != 200 {
			t.Error("the PAT doesn't work again 3 minutes after the restore")
		}
	})

	// The kubelet's sync and angband-authz's poll: up to ~1.5 minutes, separately for each replica.
	if !E.waitAllAuthz(t, t0, 3*time.Minute, changed) {
		t.Fatal("not every angband-authz replica saw the change within 3 minutes")
	}
	t.Run("T48 the App without a stored PAT", func(t *testing.T) {
		if c := E.ghCode(t, ro, repo).code; c != 200 {
			t.Fatalf("App → %d", c)
		}
		E.expectDeny(t, E.ghCode(t, pat, repo), "spike-1", "credential unavailable for secret GITHUB_TOKEN")
	})
	t.Run("T37b federation without a stored API key", func(t *testing.T) {
		if c := E.bearer(t, fed).code; c != 200 {
			t.Fatalf("federated → %d", c)
		}
		E.expectDeny(t, E.anth(t, pat, "/v1/messages/count_tokens", small, true, ""), "spike-1", "credential unavailable for secret ANTHROPIC_API_KEY")
	})
}
