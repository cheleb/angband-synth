package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// podLog is angband-authz's pod and its log, as Kubernetes serves them.
type podLog struct {
	mu    sync.Mutex
	lines []string
	times []time.Time
	// between happens once, after the log was read and before it is followed.
	between func()
}

func (l *podLog) decide(path string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(`{"time":%q,"msg":"deny","agent":"orca","namespace":"me","path":%q}`, at.Format(time.RFC3339Nano), path))
	l.times = append(l.times, at)
}

func (l *podLog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/log") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
			Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "authz-1"}}}})
		return
	}
	q := r.URL.Query()
	follow := q.Get("follow") == "true"
	since, _ := time.Parse(time.RFC3339, q.Get("sinceTime"))
	l.mu.Lock()
	next := 0
	if q.Get("tailLines") == "0" {
		next = len(l.lines)
	}
	l.mu.Unlock()
	for {
		l.mu.Lock()
		for ; next < len(l.lines); next++ {
			if !l.times[next].Before(since) {
				_, _ = io.WriteString(w, l.lines[next]+"\n")
			}
		}
		l.mu.Unlock()
		if !follow {
			if l.between != nil {
				l.between()
				l.between = nil
			}
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Following starts where the past was read: a decision made between the two is there, and none is there twice.
func TestFollowMissesNothing(t *testing.T) {
	now := time.Now()
	l := &podLog{}
	l.decide("/before-since", now.Add(-20*time.Second))
	l.decide("/past", now.Add(-5*time.Second))
	l.between = func() { l.decide("/between", time.Now()) }
	srv := httptest.NewServer(l)
	defer srv.Close()
	kc, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	c, cfg := &Client{KC: kc, Namespace: "me"}, &Config{}
	cfg.Authz.Namespace = "egress"
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	past, err := c.DirectLogs(ctx, cfg, "orca", now.Add(-10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range past.Decisions {
		got = append(got, d.Record["path"].(string))
	}
	err = c.DirectFollow(ctx, cfg, "orca", past, func(d Decision) {
		got = append(got, d.Record["path"].(string))
		switch d.Record["path"] {
		case "/between":
			l.decide("/live", time.Now())
		case "/live":
			stop()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/past", "/between", "/live"}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}
