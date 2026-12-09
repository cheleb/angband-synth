// Package logsvc is angband-logs (plans/phase-7g-users.md, decision 13): angband-authz's decisions, for one agents'
// namespace at a time, to whoever Kubernetes says may read pod logs there. It's reached through the API server's
// service proxy, which consumes the caller's Authorization header: the CLI sends its own token again in TokenHeader.
// The service asks Kubernetes who that is (TokenReview) and whether they may read pods' logs in the namespace asked
// about (SubjectAccessReview), then reads angband-authz's pods' logs itself and answers with that namespace's lines
// only. The boundary is Kubernetes RBAC, per namespace; users don't read angband-authz's logs any more.
//
// Later, a log store with tenants goes behind the same API: the CLI and its RBAC don't change.
package logsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	// TokenHeader carries the caller's own Kubernetes token (the proxy consumes Authorization).
	TokenHeader = "X-Angband-Token"
	// Path is the decisions' endpoint: ?namespace=<ns>[&agent=<name>][&since=<RFC 3339>][&follow=true].
	Path = "/v1/decisions"
	// CodeNoToken, in a refusal's message, says the caller sent no token: a client certificate can't be passed on. The
	// CLI then reads the logs directly, which only an admin may.
	CodeNoToken = "no-token"
)

// Match says whether an angband-authz log line is a decision about a pod in namespace (and, if set, of agent).
func Match(line, namespace, agent string) (time.Time, bool) {
	var m struct {
		Time      time.Time `json:"time"`
		Msg       string    `json:"msg"`
		Namespace string    `json:"namespace"`
		Agent     string    `json:"agent"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &m) != nil || (m.Msg != "allow" && m.Msg != "deny") {
		return time.Time{}, false
	}
	if namespace == "" || m.Namespace != namespace || (agent != "" && m.Agent != agent) {
		return time.Time{}, false
	}
	return m.Time, true
}

// Logs are angband-authz's replicas' logs.
type Logs interface {
	Pods(ctx context.Context) ([]string, error)
	Open(ctx context.Context, pod string, since time.Time, follow bool) (io.ReadCloser, error)
}

// KubeLogs reads them through the API server: pods labelled Selector in Namespace.
type KubeLogs struct {
	KC        kubernetes.Interface
	Namespace string
	Selector  string
}

func (k KubeLogs) Pods(ctx context.Context) ([]string, error) {
	l, err := k.KC.CoreV1().Pods(k.Namespace).List(ctx, metav1.ListOptions{LabelSelector: k.Selector})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range l.Items {
		if p.Status.Phase == corev1.PodRunning || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

func (k KubeLogs) Open(ctx context.Context, pod string, since time.Time, follow bool) (io.ReadCloser, error) {
	o := &corev1.PodLogOptions{Follow: follow}
	if follow {
		zero := int64(0)
		o.TailLines = &zero
	} else {
		st := metav1.NewTime(since)
		o.SinceTime = &st
	}
	return k.KC.CoreV1().Pods(k.Namespace).GetLogs(pod, o).Stream(ctx)
}

// Server answers Path.
type Server struct {
	KC   kubernetes.Interface // TokenReview and SubjectAccessReview
	Logs Logs
	Log  *slog.Logger
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != Path || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	ns, agent := q.Get("namespace"), q.Get("agent")
	if ns == "" {
		refuse(w, http.StatusBadRequest, "namespace is required")
		return
	}
	since := time.Now().Add(-time.Hour)
	if v := q.Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			refuse(w, http.StatusBadRequest, "since: want RFC 3339")
			return
		}
		since = t
	}
	who, status, msg := s.allowed(r.Context(), strings.TrimPrefix(r.Header.Get(TokenHeader), "Bearer "), ns)
	if status != http.StatusOK {
		s.Log.Info("refused", "user", who, "namespace", ns, "status", status, "why", msg)
		refuse(w, status, msg)
		return
	}
	s.Log.Info("decisions", "user", who, "namespace", ns, "agent", agent, "follow", q.Get("follow") == "true")
	w.Header().Set("Content-Type", "application/x-ndjson")
	if q.Get("follow") == "true" {
		s.follow(r.Context(), w, ns, agent)
		return
	}
	lines, err := s.read(r.Context(), ns, agent, since)
	if err != nil {
		s.Log.Error("angband-authz's logs", "err", err)
		refuse(w, http.StatusBadGateway, "angband-authz's logs: "+err.Error())
		return
	}
	for _, l := range lines {
		_, _ = io.WriteString(w, l+"\n")
	}
}

// allowed: who the token is, and whether they may read pods' logs in ns.
func (s *Server) allowed(ctx context.Context, token, ns string) (who string, status int, msg string) {
	if token == "" {
		return "", http.StatusBadRequest, CodeNoToken + ": send your own Kubernetes token in " + TokenHeader
	}
	tr, err := s.KC.AuthenticationV1().TokenReviews().Create(ctx, &authnv1.TokenReview{Spec: authnv1.TokenReviewSpec{Token: token}}, metav1.CreateOptions{})
	if err != nil {
		return "", http.StatusBadGateway, "token review: " + err.Error()
	}
	if !tr.Status.Authenticated {
		return "", http.StatusForbidden, "not a valid token"
	}
	u := tr.Status.User
	extra := map[string]authzv1.ExtraValue{}
	for k, v := range u.Extra {
		extra[k] = authzv1.ExtraValue(v)
	}
	sar, err := s.KC.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authzv1.SubjectAccessReview{Spec: authzv1.SubjectAccessReviewSpec{
		User: u.Username, UID: u.UID, Groups: u.Groups, Extra: extra,
		ResourceAttributes: &authzv1.ResourceAttributes{Namespace: ns, Verb: "get", Resource: "pods", Subresource: "log"},
	}}, metav1.CreateOptions{})
	if err != nil {
		return u.Username, http.StatusBadGateway, "access review: " + err.Error()
	}
	if !sar.Status.Allowed {
		return u.Username, http.StatusForbidden, fmt.Sprintf("%s may not read pods' logs in %s: no decisions from there", u.Username, ns)
	}
	return u.Username, http.StatusOK, ""
}

// read returns the namespace's decisions since a time, from every replica, in time order.
func (s *Server) read(ctx context.Context, ns, agent string, since time.Time) ([]string, error) {
	pods, err := s.Logs.Pods(ctx)
	if err != nil {
		return nil, err
	}
	type line struct {
		t time.Time
		s string
	}
	var all []line
	for _, p := range pods {
		rc, err := s.Logs.Open(ctx, p, since, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			if t, ok := Match(sc.Text(), ns, agent); ok && !t.Before(since) {
				all = append(all, line{t, sc.Text()})
			}
		}
		_ = rc.Close()
	}
	slices.SortStableFunc(all, func(a, b line) int { return a.t.Compare(b.t) })
	out := make([]string, len(all))
	for i, l := range all {
		out[i] = l.s
	}
	return out, nil
}

// follow streams the namespace's new decisions from every replica until the caller leaves.
func (s *Server) follow(ctx context.Context, w http.ResponseWriter, ns, agent string) {
	pods, err := s.Logs.Pods(ctx)
	if err != nil {
		refuse(w, http.StatusBadGateway, "angband-authz's logs: "+err.Error())
		return
	}
	flusher, _ := w.(http.Flusher)
	w.WriteHeader(http.StatusOK)
	if flusher != nil {
		flusher.Flush()
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range pods {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rc, err := s.Logs.Open(ctx, p, time.Time{}, true)
			if err != nil {
				s.Log.Warn("follow", "pod", p, "err", err)
				return
			}
			defer func() { _ = rc.Close() }()
			sc := bufio.NewScanner(rc)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				if _, ok := Match(sc.Text(), ns, agent); ok {
					mu.Lock()
					_, _ = io.WriteString(w, sc.Text()+"\n")
					if flusher != nil {
						flusher.Flush()
					}
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
}

// refuse answers with a Kubernetes Status, which client-go reads through the service proxy, message intact. Never a
// 401: a client reads that as its own credentials being refused by the API server (and an exec plugin refreshes).
func refuse(w http.ResponseWriter, code int, msg string) {
	reason := metav1.StatusReasonBadRequest
	switch code {
	case http.StatusForbidden:
		reason = metav1.StatusReasonForbidden
	case http.StatusBadGateway:
		reason = metav1.StatusReasonServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status: metav1.StatusFailure, Code: int32(code), Reason: reason, Message: "angband-logs: " + msg})
}
