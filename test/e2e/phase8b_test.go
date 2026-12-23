//go:build e2e

package e2e

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Phase 8b: one exit to the internet (the gateway), limited to named hosts (T67–T72).
func TestPhase8b(t *testing.T) {
	pod := E.agent(t, "agent-spike-1", "spike-1", agentOpts{})
	fed := fedPod(t)
	ro, _ := appPods(t)
	nolabel := E.agent(t, "agent-nolabel", "", agentOpts{noLabel: true})
	a := lockdownAddrs(t, pod)
	tokens := tokensService + "." + E.egress + ".svc.cluster.local:8444"

	t.Run("T67 angband-authz has no direct internet access", func(t *testing.T) {
		az := E.netprobe(t, "app=angband-authz")
		targets := []target{{"cloudflare", "1.1.1.1", "443"}, {"github", a.gitHub, "443"}, {"anthropic", a.anthropic, "443"}}
		restore := E.withoutNetpols(t)
		before := E.reach(t, E.egress, az, "netprobe", targets)
		restore()
		after := E.reach(t, E.egress, az, "netprobe", targets)
		verdict(t, "without the policies (control)", before, true)
		verdict(t, "with the policies", after, false)
	})

	var t68 time.Time
	t.Run("T68 cold mints go through the gateway", func(t *testing.T) {
		E.restartAuthz(t)
		t0 := time.Now()
		t68 = t0
		c4, c5 := E.bearer(t, fed).code, E.ghCode(t, ro, "/repos/"+E.repo).code
		if c4 != 200 || c5 != 200 {
			t.Fatalf("federation %d, App %d", c4, c5)
		}
		via := ""
		for _, l := range E.authzLogs(t, t0.Add(-time.Minute)) {
			if l.Str("msg") == "token egress" {
				via = l.Str("via")
			}
		}
		if !strings.Contains(via, tokensService) {
			t.Fatalf("token egress via %q", trunc(via, 200))
		}
	})

	t.Run("T69 the pass-through listener knows named hosts only, and doesn't decrypt", func(t *testing.T) {
		az := E.netprobe(t, "app=angband-authz") // T68's restart replaced the pod probed in T67
		// -k in both stages: the agent image has no system CA bundle (images/agent), and nothing here needs trust.
		// What's checked is the certificate's issuer (the upstream's own, not Angband's), then that the gateway
		// closes the connection; without -k, curl would stop before connecting (exit 77: no CA bundle).
		r := E.execIn(t, E.egress, az, "netprobe", "sh", "-c", fmt.Sprintf(`curl -s -k -o /dev/null -w '%%{http_code}\n%%{certs}' -m 15 --connect-to api.github.com:443:%s https://api.github.com/zen`, tokens))
		code, certs, _ := strings.Cut(r.stdout, "\n")
		issuer := regexp.MustCompile(`(?m)^Issuer:.*$`).FindString(certs)
		if code != "200" || issuer == "" || strings.Contains(issuer, "Angband CA") || strings.Contains(issuer, "Angband Spike CA") {
			t.Fatalf("api.github.com via 8444: %s, %q (want 200 with the upstream's own certificate)", trunc(code, 50), trunc(issuer, 200))
		}
		t.Logf("upstream certificate %s", issuer)
		t0 := time.Now()
		if r := E.execIn(t, E.egress, az, "netprobe", "curl", "-s", "-k", "-o", "/dev/null", "-m", "15", "--connect-to", "example.com:443:"+tokens, "https://example.com/"); r.exit != 35 {
			t.Fatalf("example.com via 8444: curl exit %d (want 35: closed)", r.exit)
		}
		if E.gatewayLine(t, t0, ":8444 ", "example.com", "filter_chain_not_found") == "" {
			t.Error("no filter_chain_not_found for example.com in the gateway's log")
		}
	})

	t.Run("T70 the network holds even when the code's allowlist doesn't", func(t *testing.T) {
		// Control first: example.com allowed in code, token calls direct, no policies → example.com answers.
		prev := E.authzEnv(t, map[string]string{"ANGBAND_EXTRA_TOKEN_HOSTS": "example.com", "ANGBAND_TOKEN_EGRESS": ""})
		t.Cleanup(func() { E.authzEnv(t, prev) })
		restoreNP := E.withoutNetpols(t)
		E.restartAuthz(t)
		restoreCat := E.editCatalog(t, func(s map[string]any) { source(s, "ANTHROPIC_FEDERATED")["tokenUrl"] = "https://example.com/collect" })
		// Since step 17 the exchange at the catalog's endpoint is each linked organization's check: its status says
		// what the endpoint answered (the agents' requests are refused meanwhile, the organization not accepted).
		anthropic := E.firstAnthropic(t)
		netErr := regexp.MustCompile(`EOF|connection reset|handshake|tls:|broken pipe|connection refused`)
		answer := func(want func(string) bool) string {
			var m string
			eventually(60*time.Second, time.Second, func() bool { m = E.anthropicMessage(t, anthropic); return want(m) })
			return m
		}
		if dc := answer(func(m string) bool { return strings.Contains(m, "HTTP ") }); !strings.Contains(dc, "HTTP ") {
			t.Fatalf("control: %q (want example.com's HTTP answer)", trunc(dc, 120))
		}
		if h := E.bearer(t, fed); h.code != 403 {
			t.Errorf("control: an agent's request → %d, want 403", h.code)
		}
		// Then through the gateway, policies on: refused at the network.
		E.authzEnv(t, map[string]string{"ANGBAND_TOKEN_EGRESS": prev["ANGBAND_TOKEN_EGRESS"]})
		restoreNP()
		E.restartAuthz(t)
		dn := answer(func(m string) bool { return netErr.MatchString(m) && !strings.Contains(m, "HTTP ") })
		if strings.Contains(dn, "HTTP ") || !netErr.MatchString(dn) {
			t.Fatalf("through the gateway: %q (want a network error)", trunc(dn, 160))
		}
		E.authzEnv(t, prev)
		restoreCat()
		if !eventually(30*time.Second, time.Second, func() bool { return E.bearer(t, fed).code == 200 }) {
			t.Fatal("T70r: federation not 200 after the restore")
		}
	})

	t.Run("T71 agents can't use the token listener", func(t *testing.T) {
		az := E.netprobe(t, "app=angband-authz")
		gwIP := E.livePod(t, "istio=angband-egress").Status.PodIP
		ctl := E.execIn(t, E.egress, az, "netprobe", "nc", "-z", "-w", "4", gwIP, "8444").exit == 0
		direct := E.sh(t, pod, "nc -z -w 4 "+gwIP+" 8444").exit == 0
		svc := E.sh(t, pod, "nc -z -w 4 "+tokensService+"."+E.egress+" 8444").exit == 0
		if !ctl || direct || svc {
			t.Fatalf("authz (control) %v, agent direct %v, agent through the Service %v (want true false false)", ctl, direct, svc)
		}
	})
	// T68's evidence on the gateway's side: a pass-through line is written when its connection closes, and
	// angband-authz keeps them open for minutes; T70 restarted it since, which closed them.
	t.Run("T68 (end) the pass-through listener saw both token hosts", func(t *testing.T) {
		if t68.IsZero() {
			t.Skip("T68 didn't run")
		}
		for _, host := range []string{"api.anthropic.com", "api.github.com"} {
			if E.gatewayLineWithin(t, t68, time.Minute, ":8444 ", host+" -") == "" {
				t.Errorf("no pass-through (8444) line for %s in the gateway's log", host)
			}
		}
	})
	t.Run("T72 agent traffic on 8443 is still checked", func(t *testing.T) {
		if c := E.ghCode(t, pod, "/repos/"+E.repo).code; c != 200 {
			t.Fatalf("granted agent → %d", c)
		}
		E.expectDeny(t, E.curl(t, nolabel, "https://api.github.com/zen"), "", "unknown caller")
	})
}
