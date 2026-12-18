//go:build e2e

package e2e

import (
	"fmt"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Phase 8, step 6b: personal secrets through the API, which can write them and not read them (T125). Carol's, who has
// none (T117b needs her without one, before and after).
func TestSecretsThroughTheAPI(t *testing.T) {
	const name, key = "t125", "CLAUDE_OAUTH"
	c := apiConnect(t)
	carol, _ := apiUser(t, c, "e2e-carol", carolID)
	synced := "angband-user-" + carolID + "-claude-oauth"
	gone := func() bool {
		_, err := E.kc.CoreV1().Secrets("angband-user-secrets").Get(bg(t), synced, metav1.GetOptions{})
		return apierrors.IsNotFound(err)
	}
	creds, err := E.kc.CoreV1().Secrets("angband-e2e-upstream").Get(bg(t), "angband-fake-upstream-creds", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	value := string(creds.Data["claude-oauth-bob"]) // a subscription the fake knows
	if value == "" || !gone() {
		t.Fatal("the control: no value to store, or Carol has one already")
	}
	t.Cleanup(func() {
		agentDown(t, carol.ns, name)
		_ = carol.run(t, "", "secrets", "delete", key)
		if !eventually(2*time.Minute, 2*time.Second, gone) {
			t.Error("Carol's value is still there: T117b needs her without one")
		}
	})

	t.Run("T125a a user stores their own value, and their agent works with it", func(t *testing.T) {
		if r := carol.run(t, "", "secrets"); r.code != 0 || !strings.Contains(r.stdout, key) || strings.Contains(r.stdout, "20") {
			t.Fatalf("before: %s", r)
		}
		if r := carol.run(t, value+"\n", "secrets", "set", key); r.code != 0 || strings.Contains(r.stdout+r.stderr, value) {
			t.Fatalf("set: exit %d", r.code)
		}
		if r := carol.run(t, "", "secrets"); r.code != 0 || !strings.Contains(r.stdout, "20") {
			t.Errorf("after: %s", r)
		}
		start := time.Now()
		var r cliResult
		if !eventually(2*time.Minute, 2*time.Second, func() bool {
			r = carol.run(t, "", "up", E.repo, "--name", name, "--anthropic", "personal", "--ttl", "20m")
			return r.code == 0 || !strings.Contains(r.stdout+r.stderr, "NoPersonalValue")
		}) || r.code != 0 {
			t.Fatalf("up as Carol: %s", r)
		}
		t.Logf("usable, and the agent up, %s after it was stored", time.Since(start).Round(time.Second))
		h := E.curlIn(t, carol.ns, "agent-"+name+"-0", fmt.Sprintf(`-m 30 -H "Authorization: Bearer $CLAUDE_CODE_OAUTH_TOKEN" -H '%s' -H 'content-type: application/json' -d '{"model":"%s","messages":[]}' https://api.anthropic.com/v1/messages/count_tokens`, anthropicVersion, model))
		if h.code != 200 || !strings.Contains(h.body, `"subscriber":"bob"`) {
			t.Errorf("count_tokens from Carol's agent: %d %q", h.code, trunc(h.body, 200))
		}
	})

	t.Run("T125b the API never gives it back, nor logs it", func(t *testing.T) {
		tok := c.token(t, "e2e-carol", carolID)
		if r := c.call(t, nethttp.MethodGet, "/me/secrets", tok, nil); r.code != nethttp.StatusOK || strings.Contains(string(r.body), value) {
			t.Errorf("the list: %d", r.code)
		}
		if r := c.call(t, nethttp.MethodGet, "/me/secrets/"+key, tok, nil); r.code == nethttp.StatusOK || strings.Contains(string(r.body), value) {
			t.Errorf("reading one: %d", r.code)
		}
		pods, err := E.kc.CoreV1().Pods(apiNS).List(bg(t), metav1.ListOptions{LabelSelector: "app=angband-api"})
		if err != nil || len(pods.Items) == 0 {
			t.Fatalf("angband-api's pods: %v", err)
		}
		for _, p := range pods.Items {
			b, err := E.kc.CoreV1().Pods(apiNS).GetLogs(p.Name, &corev1.PodLogOptions{}).DoRaw(bg(t))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), "personal secret stored") || strings.Contains(string(b), value) {
				t.Errorf("%s's log: the value, or no word of it being stored", p.Name)
			}
		}
	})

	t.Run("T125c the store holds the API to that: it writes users' values, reads none but its own, and touches nothing else", func(t *testing.T) {
		jwt, err := E.kc.CoreV1().ServiceAccounts(apiNS).CreateToken(bg(t), "angband-api",
			&authnv1.TokenRequest{Spec: authnv1.TokenRequestSpec{Audiences: []string{"openbao"}}}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		bao := func(cmd string) result {
			return E.exec(t, "openbao", "openbao-0", "sh", "-c", fmt.Sprintf(`export BAO_ADDR=https://127.0.0.1:8200 BAO_SKIP_VERIFY=true
				BAO_TOKEN=$(bao write -field=token auth/kubernetes/login role=angband-e2e-api jwt=%s) || exit 99; export BAO_TOKEN
				bao %s 2>&1`, jwt.Status.Token, cmd))
		}
		own := "e2e/users/" + carolID + "/E2E_PROBE"
		if r := bao("kv put -mount=angband " + own + " value=probe"); r.exit != 0 {
			t.Fatalf("the control, a user's value: %d %s", r.exit, trunc(r.stdout, 300))
		}
		// Its own, the web login's, it reads: only the length is printed.
		if r := bao("kv get -mount=angband -field=value e2e/api/GITHUB_OAUTH_CLIENT_SECRET | wc -c"); r.exit != 0 || strings.TrimSpace(r.stdout) != "40" {
			t.Errorf("its own value: exit %d, %s bytes", r.exit, trunc(r.stdout, 100))
		}
		for what, cmd := range map[string]string{
			"writing its own":            "kv put -mount=angband e2e/api/GITHUB_OAUTH_CLIENT_SECRET value=x",
			"reading it back":            "read angband/data/" + own,
			"reading another user's":     "read angband/data/e2e/users/" + aliceID + "/" + key,
			"reading the environment's":  "read angband/data/e2e/GITHUB_TOKEN",
			"writing the environment's":  "kv put -mount=angband e2e/E2E_PROBE value=x",
			"deleting the environment's": "delete angband/metadata/e2e/E2E_PROBE",
			"listing the users":          "list angband/metadata/e2e/users",
			"another environment's":      "kv put -mount=angband prod/users/" + carolID + "/E2E_PROBE value=x",
			"signing with the App's key": "write transit/sign/github-app-e2e/sha2-256 input=eA==",
		} {
			if r := bao(cmd); r.exit == 0 || !strings.Contains(r.stdout, "permission denied") {
				t.Errorf("%s: exit %d %s", what, r.exit, trunc(r.stdout, 300))
			}
		}
		if r := bao("delete angband/metadata/" + own); r.exit != 0 {
			t.Errorf("deleting it: %d %s", r.exit, trunc(r.stdout, 300))
		}
	})

	t.Run("T125d deleted: the next agent is refused, saying what to do", func(t *testing.T) {
		if r := carol.run(t, "", "secrets", "delete", key); r.code != 0 {
			t.Fatalf("delete: %s", r)
		}
		if !eventually(2*time.Minute, 2*time.Second, gone) {
			t.Fatal("still synced 2 minutes later")
		}
		t.Cleanup(func() { agentDown(t, carol.ns, name+"d") })
		r := carol.run(t, "", "up", E.repo, "--name", name+"d", "--anthropic", "personal", "--ttl", "5m")
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "angband secrets set "+key) {
			t.Errorf("up without a value: %s", r)
		}
	})
}
