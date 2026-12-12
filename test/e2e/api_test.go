//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/apiclient"
)

// angband-api (plans/phase-8-api-and-web.md, step 2): T119. The tests are a client from outside the cluster: through
// the ingress gateway (a port-forward to it, kind having no LoadBalancer), trusting the cluster's CA, logged in with
// the fake GitHub's device flow, where a person approves the code with their own token.
const (
	apiName   = "api.angband-e2e.test" // = deploy/values/e2e.yaml api.host
	apiNS     = "angband-api"
	ingressNS = "angband-ingress"
	apiClient = "angband-e2e/1.0.0" // the Angband-Client header; minClientVersions has angband-e2e 1.0.0
)

type apiConn struct {
	http *nethttp.Client
	tr   *nethttp.Transport // its dial and TLS, for a WebSocket
	base string
	fwd  *forwarder
	ca   string // PEM: the CA that signs the API\'s certificate
}

// apiConnect port-forwards to an ingress gateway pod and returns a client that dials it, TLS checked against the
// CA bundle agents trust (the same CA signs the API's certificate) for the API's name.
func apiConnect(t *testing.T) *apiConn {
	t.Helper()
	pods, err := E.kc.CoreV1().Pods(ingressNS).List(bg(t), metav1.ListOptions{LabelSelector: "istio=angband-ingress", FieldSelector: "status.phase=Running"})
	if err != nil || len(pods.Items) == 0 {
		t.Fatalf("no ingress gateway pod: %v", err)
	}
	rt, upgrader, err := spdy.RoundTripperFor(E.cfg)
	if err != nil {
		t.Fatal(err)
	}
	u := E.kc.CoreV1().RESTClient().Post().Resource("pods").Namespace(ingressNS).Name(pods.Items[0].Name).SubResource("portforward").URL()
	dialer := spdy.NewDialerForStreaming(upgrader, &nethttp.Client{Transport: rt}, nethttp.MethodPost, u)
	f, err := newForwarder(dialer, "8443")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.close)
	ca, err := E.kc.CoreV1().ConfigMaps(E.ns).Get(bg(t), "angband-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(ca.Data["ca.crt"])) {
		t.Fatal("angband-ca: no certificate")
	}
	tr := &nethttp.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, f.addr)
		},
	}
	return &apiConn{http: &nethttp.Client{Transport: tr, Timeout: 30 * time.Second}, tr: tr, base: "https://" + apiName + "/v1",
		fwd: f, ca: ca.Data["ca.crt"]}
}

// forwarder forwards a local port to a pod's, each connection on a stream connection of its own. client-go's
// PortForwarder shares one between them and closes it at the first error on any: the gateway resets a connection now
// and then after a WebSocket (the client's close crossing its own), which then cut the requests in flight and left the
// port closed for the CLI, another process. Here, as through a LoadBalancer, a reset ends that connection only.
type forwarder struct {
	addr   string
	port   string // the pod's
	dialer httpstream.Dialer
	ln     net.Listener
	mu     sync.Mutex
	conns  map[net.Conn]bool // nil once closed
	wg     sync.WaitGroup
}

func newForwarder(dialer httpstream.Dialer, port string) (*forwarder, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &forwarder{addr: ln.Addr().String(), port: port, dialer: dialer, ln: ln, conns: map[net.Conn]bool{}}
	f.wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return // closed
			}
			f.mu.Lock()
			if f.conns == nil {
				f.mu.Unlock()
				_ = c.Close()
				return
			}
			f.conns[c] = true
			f.mu.Unlock()
			f.wg.Go(func() {
				f.forward(c)
				_ = c.Close()
				f.mu.Lock()
				delete(f.conns, c)
				f.mu.Unlock()
			})
		}
	})
	return f, nil
}

// close ends the listener and every connection, and waits for them.
func (f *forwarder) close() {
	_ = f.ln.Close()
	f.mu.Lock()
	for c := range f.conns {
		_ = c.Close()
	}
	f.conns = nil
	f.mu.Unlock()
	f.wg.Wait()
}

// forward carries one connection, until either side ends it. An error is the client's to see: its connection closes.
func (f *forwarder) forward(c net.Conn) {
	sc, _, err := f.dialer.Dial(portforward.PortForwardProtocolV1Name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "port-forward to the ingress gateway: %v\n", err)
		return
	}
	defer func() { _ = sc.Close() }()
	h := nethttp.Header{}
	h.Set(corev1.StreamType, corev1.StreamTypeError)
	h.Set(corev1.PortHeader, f.port)
	h.Set(corev1.PortForwardRequestIDHeader, "0")
	es, err := sc.CreateStream(h)
	if err != nil {
		fmt.Fprintf(os.Stderr, "port-forward to the ingress gateway: %v\n", err)
		return
	}
	_ = es.Close()                                 // nothing to send on it
	go func() { _, _ = io.Copy(io.Discard, es) }() // ends with sc
	h.Set(corev1.StreamType, corev1.StreamTypeData)
	ds, err := sc.CreateStream(h)
	if err != nil {
		fmt.Fprintf(os.Stderr, "port-forward to the ingress gateway: %v\n", err)
		return
	}
	go func() {
		_, _ = io.Copy(ds, c)
		_ = ds.Close() // the client sends no more; the answer may still come
	}()
	_, _ = io.Copy(c, ds)
}

type apiResp struct {
	code int
	body []byte
}

func (r apiResp) String() string { return fmt.Sprintf("%d %s", r.code, trunc(string(r.body), 400)) }

// problem is the response's problem code ("" if it isn't one).
func (r apiResp) problem() string {
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(r.body, &p)
	return p.Code
}

func (c *apiConn) call(t *testing.T, method, path, token string, body any, hdr ...string) apiResp {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := nethttp.NewRequestWithContext(bg(t), method, c.base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Angband-Client", apiClient)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return apiResp{resp.StatusCode, b}
}

func decode[T any](t *testing.T, r apiResp) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(r.body, &v); err != nil {
		t.Fatalf("%s: %v", r, err)
	}
	return v
}

// approve is the person typing the code on github.com while signed in: the fake's door, with their own token.
func approve(t *testing.T, who, userCode string) {
	t.Helper()
	tok, err := os.ReadFile(filepath.Join(E.creds, "writer-token-"+who))
	if err != nil {
		t.Fatal(err)
	}
	out, err := E.kc.CoreV1().RESTClient().Post().
		AbsPath("/api/v1/namespaces/angband-e2e-upstream/services/https:angband-fake-upstream:443/proxy/login/device").
		SetHeader("X-Fake-Host", "github.com").SetHeader("X-Fake-Authorization", "token "+strings.TrimSpace(string(tok))).
		SetHeader("Content-Type", "application/x-www-form-urlencoded").
		Body([]byte(url.Values{"user_code": {userCode}}.Encode())).DoRaw(bg(t))
	if err != nil {
		t.Fatalf("%s approves %s: %v: %s", who, userCode, err, out)
	}
}

// login runs the device flow as a GitHub account, and returns the API's last answer: 200 with a token, or a problem.
func (c *apiConn) login(t *testing.T, who string) apiResp {
	t.Helper()
	r := c.call(t, nethttp.MethodPost, "/login/device", "", nil)
	if r.code != nethttp.StatusOK {
		t.Fatalf("start a login: %s", r)
	}
	dl := decode[gen.DeviceLogin](t, r)
	if r := c.call(t, nethttp.MethodPost, "/login/device/token", "", gen.DeviceTokenRequest{LoginId: dl.LoginId}); r.code != nethttp.StatusAccepted {
		t.Fatalf("before approval, want 202: %s", r)
	}
	approve(t, who, dl.UserCode)
	return c.call(t, nethttp.MethodPost, "/login/device/token", "", gen.DeviceTokenRequest{LoginId: dl.LoginId})
}

func (c *apiConn) token(t *testing.T, who, wantID string) string {
	t.Helper()
	r := c.login(t, who)
	if r.code != nethttp.StatusOK {
		t.Fatalf("%s's login: %s", who, r)
	}
	tok := decode[gen.Token](t, r)
	if tok.User.Id.String() != wantID || tok.User.Github != who {
		t.Fatalf("%s logged in as %+v", who, tok.User)
	}
	return tok.Token
}

func TestAPI(t *testing.T) {
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	_, _ = chartUser(t, "e2e-bob", bobID) // Bob's ServiceAccount: the API impersonates it
	aliceNS, bobNS := "angband-u-"+aliceID, "angband-u-"+bobID
	const name, run = "t119", "t119-run01"
	t.Cleanup(func() { agentDown(t, alice.ns, name) }) // the tests' rights: a broken port-forward can't leave it behind

	// Alice's agent, started the usual way (through the gateway, so angband-authz has decisions for it), and a run
	// of hers (a suspended Job: listed, never started).
	start := time.Now()
	if r := alice.run(t, "", "up", E.repo, "--name", name, "--ttl", "20m"); r.code != 0 {
		t.Fatalf("up as Alice: %s", r)
	}
	if _, ok := E.waitLogFor(t, start, 30*time.Second, func(l LogLine) bool { return l.Str("msg") == "allow" && l.Str("agent") == name }); !ok {
		t.Fatal("no decision for Alice's agent")
	}
	suspend := true
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: run, Labels: map[string]string{agent.LabelRun: "true", agent.LabelAgent: run}},
		Spec: batchv1.JobSpec{Suspend: &suspend, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			RestartPolicy:   corev1.RestartPolicyNever,
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: &suspend, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
			Containers: []corev1.Container{{Name: "run", Image: E.agentImage, SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: new(bool), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}}}}}},
	}
	if _, err := E.kc.BatchV1().Jobs(aliceNS).Create(bg(t), job, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bgp := metav1.DeletePropagationBackground
		_ = E.kc.BatchV1().Jobs(aliceNS).Delete(bg(t), run, metav1.DeleteOptions{PropagationPolicy: &bgp})
	})

	var aliceTok, bobTok string
	t.Run("T119a a user logs in with GitHub, through the API", func(t *testing.T) {
		if r := c.call(t, nethttp.MethodGet, "/info", "", nil); r.code != nethttp.StatusOK {
			t.Fatalf("info: %s", r)
		}
		aliceTok = c.token(t, "e2e-alice", aliceID)
		bobTok = c.token(t, "e2e-bob", bobID)
		if me := decode[gen.Me](t, c.call(t, nethttp.MethodGet, "/me", aliceTok, nil)); me.Id.String() != aliceID {
			t.Errorf("Alice's /me: %+v", me)
		}
	})
	if aliceTok == "" || bobTok == "" {
		t.Fatal("no tokens: the rest can't run")
	}

	t.Run("T119b no token, a forged one, or a client too old: refused", func(t *testing.T) {
		if r := c.call(t, nethttp.MethodGet, "/agents", "", nil); r.code != nethttp.StatusUnauthorized {
			t.Errorf("no token: %s", r)
		}
		forged := aliceTok[:len(aliceTok)-8] + strings.Repeat("A", 8)
		if r := c.call(t, nethttp.MethodGet, "/agents", forged, nil); r.code != nethttp.StatusUnauthorized {
			t.Errorf("a forged token: %s", r)
		}
		if r := c.call(t, nethttp.MethodGet, "/me", aliceTok, nil, "Angband-Client", "angband-e2e/0.9.0"); r.code != nethttp.StatusUpgradeRequired {
			t.Errorf("an old client: %s", r)
		}
	})

	t.Run("T119c Alice sees her agent, her run and its decisions", func(t *testing.T) {
		agents := decode[gen.AgentList](t, c.call(t, nethttp.MethodGet, "/agents", aliceTok, nil)).Agents
		if !slices.ContainsFunc(agents, func(a gen.Agent) bool { return a.Name == name }) {
			t.Errorf("Alice's agents: %+v", agents)
		}
		if r := c.call(t, nethttp.MethodGet, "/agents/"+name, aliceTok, nil); r.code != nethttp.StatusOK {
			t.Errorf("Alice's agent: %s", r)
		}
		runs := decode[gen.RunList](t, c.call(t, nethttp.MethodGet, "/runs", aliceTok, nil)).Runs
		if !slices.ContainsFunc(runs, func(r gen.Run) bool { return r.Name == run }) {
			t.Errorf("Alice's runs: %+v", runs)
		}
		since := url.QueryEscape(start.Add(-time.Minute).UTC().Format(time.RFC3339))
		ds := decode[gen.DecisionList](t, c.call(t, nethttp.MethodGet, "/agents/"+name+"/decisions?since="+since, aliceTok, nil)).Decisions
		if !slices.ContainsFunc(ds, func(d gen.Decision) bool { return d.Verdict == gen.Allow }) {
			t.Errorf("Alice's agent's decisions: %d, none an allow", len(ds))
		}
	})

	t.Run("T119d Bob, through the API, sees none of Alice's", func(t *testing.T) {
		if agents := decode[gen.AgentList](t, c.call(t, nethttp.MethodGet, "/agents", bobTok, nil)).Agents; slices.ContainsFunc(agents, func(a gen.Agent) bool { return a.Name == name }) {
			t.Errorf("Bob lists Alice's agent: %+v", agents)
		}
		if runs := decode[gen.RunList](t, c.call(t, nethttp.MethodGet, "/runs", bobTok, nil)).Runs; slices.ContainsFunc(runs, func(r gen.Run) bool { return r.Name == run }) {
			t.Errorf("Bob lists Alice's run: %+v", runs)
		}
		for _, p := range []string{"/agents/" + name, "/agents/" + name + "/decisions", "/runs/" + run} {
			if r := c.call(t, nethttp.MethodGet, p, bobTok, nil); r.code != nethttp.StatusNotFound {
				t.Errorf("Bob GET %s: %s", p, r)
			}
		}
		// The control: Bob's namespace exists and is his; the API reads it as him.
		if _, err := E.kc.CoreV1().Namespaces().Get(bg(t), bobNS, metav1.GetOptions{}); err != nil {
			t.Fatal(err)
		}
		if r := c.call(t, nethttp.MethodGet, "/agents", bobTok, nil); r.code != nethttp.StatusOK {
			t.Errorf("Bob's own agents: %s", r)
		}
	})

	t.Run("T119e a GitHub account that isn't a user gets no token", func(t *testing.T) {
		r := c.login(t, "e2e-dan")
		if r.code != nethttp.StatusForbidden || r.problem() != "not_a_user" {
			t.Errorf("e2e-dan's login: %s", r)
		}
		if bytes.Contains(r.body, []byte(`"token"`)) {
			t.Errorf("a token for someone who isn't a user: %s", r)
		}
	})

	t.Run("T119f a user removed from the list is refused at the next call", func(t *testing.T) {
		cm, err := E.kc.CoreV1().ConfigMaps(apiNS).Get(bg(t), "angband-api", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		orig := cm.Data["config.yaml"]
		var cfg map[string]any
		if err := yaml.Unmarshal([]byte(orig), &cfg); err != nil {
			t.Fatal(err)
		}
		users := cfg["users"].([]any)
		cfg["users"] = slices.DeleteFunc(slices.Clone(users), func(u any) bool { return u.(map[string]any)["id"] == bobID })
		b, _ := json.Marshal(cfg)
		cm.Data["config.yaml"] = string(b) // JSON is YAML
		if _, err := E.kc.CoreV1().ConfigMaps(apiNS).Update(bg(t), cm, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		restore := func() {
			cm, err := E.kc.CoreV1().ConfigMaps(apiNS).Get(bg(t), "angband-api", metav1.GetOptions{})
			if err == nil {
				cm.Data["config.yaml"] = orig
				_, err = E.kc.CoreV1().ConfigMaps(apiNS).Update(bg(t), cm, metav1.UpdateOptions{})
			}
			if err != nil {
				t.Errorf("restoring the API's configuration: %v", err)
			}
		}
		defer restore()
		// The kubelet updates the mounted file (10 s sync on this cluster, plus its cache), the API re-reads it every 10 s.
		var last apiResp
		if !eventually(2*time.Minute, 5*time.Second, func() bool {
			last = c.call(t, nethttp.MethodGet, "/me", bobTok, nil)
			return last.code == nethttp.StatusUnauthorized
		}) {
			t.Fatalf("Bob, removed, still gets: %s", last)
		}
		if r := c.call(t, nethttp.MethodGet, "/me", aliceTok, nil); r.code != nethttp.StatusOK {
			t.Errorf("the control, Alice still in: %s", r)
		}
		restore()
		if !eventually(2*time.Minute, 5*time.Second, func() bool {
			return c.call(t, nethttp.MethodGet, "/me", bobTok, nil).code == nethttp.StatusOK
		}) {
			t.Error("Bob, put back, is still refused")
		}
	})
}

// apiUser is a chart user (chartUser) logged in to angband-api: the GitHub account who, approved through the fake's
// device flow, its token saved as angband login saves it, with the CA and the port-forward's address.
func apiUser(t *testing.T, c *apiConn, who, id string) (user, *kubernetes.Clientset) {
	t.Helper()
	u, kc := chartUser(t, who, id)
	l := apiclient.Login{API: "https://" + apiName, CA: c.ca, Address: c.fwd.addr, Token: c.token(t, who, id),
		ExpiresAt: time.Now().Add(time.Hour), GitHub: who}
	b, _ := json.Marshal(l)
	u.login = filepath.Join(t.TempDir(), who+"-login.json")
	if err := os.WriteFile(u.login, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return u, kc
}
