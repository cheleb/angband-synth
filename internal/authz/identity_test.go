package authz

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func pod(uid, name, run, ip string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Name: name, Labels: map[string]string{AgentLabel: run}},
		Status:     corev1.PodStatus{PodIP: ip, Phase: phase},
	}
}

func newID() *Identity { return NewIdentity(slog.New(slog.NewTextHandler(io.Discard, nil))) }

func runAt(id *Identity, ip string) string {
	if info, ok := id.Lookup(ip); ok {
		return info.Agent
	}
	return "<none>"
}

// T10a: IP reuse never hands the old run's identity to the new pod.
func TestIdentityIPReuse(t *testing.T) {
	id := newID()
	a := pod("uid-a", "a", "run-a", "10.0.0.7", corev1.PodRunning)
	b := pod("uid-b", "b", "run-b", "10.0.0.7", corev1.PodRunning)

	id.Upsert(a)
	if got := runAt(id, "10.0.0.7"); got != "run-a" {
		t.Fatalf("want run-a, got %s", got)
	}
	id.Delete(a)
	if got := runAt(id, "10.0.0.7"); got != "<none>" {
		t.Fatalf("after delete want <none>, got %s", got)
	}
	id.Upsert(b)
	if got := runAt(id, "10.0.0.7"); got != "run-b" {
		t.Fatalf("new pod on reused IP: want run-b, got %s", got)
	}
}

// T10a: a stale event for the old pod, arriving after the new pod took the IP, doesn't evict it.
func TestIdentityStaleEvents(t *testing.T) {
	id := newID()
	a := pod("uid-a", "a", "run-a", "10.0.0.7", corev1.PodRunning)
	b := pod("uid-b", "b", "run-b", "10.0.0.7", corev1.PodRunning)
	id.Upsert(a)
	id.Upsert(b) // b took the IP before a's delete was seen
	if got := runAt(id, "10.0.0.7"); got != "run-b" {
		t.Fatalf("want run-b, got %s", got)
	}
	id.Delete(a)
	if got := runAt(id, "10.0.0.7"); got != "run-b" {
		t.Fatalf("stale delete evicted the new pod: got %s", got)
	}
	aDone := pod("uid-a", "a", "run-a", "10.0.0.7", corev1.PodSucceeded)
	id.Upsert(aDone)
	if got := runAt(id, "10.0.0.7"); got != "run-b" {
		t.Fatalf("stale update evicted the new pod: got %s", got)
	}
}

func TestIdentityOnlyRunningNonTerminating(t *testing.T) {
	id := newID()
	id.Upsert(pod("u1", "p", "r", "10.0.0.8", corev1.PodPending))
	if got := runAt(id, "10.0.0.8"); got != "<none>" {
		t.Fatalf("pending pod mapped: %s", got)
	}
	p := pod("u1", "p", "r", "10.0.0.8", corev1.PodRunning)
	id.Upsert(p)
	if got := runAt(id, "10.0.0.8"); got != "r" {
		t.Fatalf("running pod not mapped: %s", got)
	}
	now := metav1.Now()
	p.DeletionTimestamp = &now // terminating: still phase Running, but must be unmapped at once
	id.Upsert(p)
	if got := runAt(id, "10.0.0.8"); got != "<none>" {
		t.Fatalf("terminating pod still mapped: %s", got)
	}
}

func TestIdentityNoLabel(t *testing.T) {
	id := newID()
	p := pod("u2", "nolabel", "", "10.0.0.9", corev1.PodRunning)
	id.Upsert(p)
	info, ok := id.Lookup("10.0.0.9")
	if !ok || info.Agent != "" {
		t.Fatalf("want mapped with empty run, got %+v %v", info, ok)
	}
}

// awaited asks who is at ip, and says how long the answer took, on synctest's clock.
func awaited(ctx context.Context, id *Identity, ip string) (agent string, took time.Duration) {
	t0 := time.Now()
	info, ok := id.Await(ctx, ip)
	if !ok {
		info.Agent = "<none>"
	}
	return info.Agent, time.Since(t0)
}

func TestIdentityAwait(t *testing.T) {
	const ip = "10.0.0.7"
	running := func(uid, agent, ip string) *corev1.Pod { return pod(uid, agent+"-0", agent, ip, corev1.PodRunning) }
	terminating := func(uid, agent string) *corev1.Pod {
		p, now := running(uid, agent, ip), metav1.Now()
		p.DeletionTimestamp = &now
		return p
	}
	for name, c := range map[string]struct {
		before func(*Identity)
		during func(*Identity) // 300 ms after the request
		ctx    time.Duration   // the request's own deadline, if any
		agent  string
		took   time.Duration
	}{
		"known: no wait":                     {before: func(id *Identity) { id.Upsert(running("a", "a", ip)) }, agent: "a"},
		"known soon after":                   {during: func(id *Identity) { id.Upsert(running("a", "a", ip)) }, agent: "a", took: 300 * time.Millisecond},
		"never known: refused after a while": {agent: "<none>", took: awaitPod},
		"another pod's event isn't its own":  {during: func(id *Identity) { id.Upsert(running("b", "b", "10.0.0.8")) }, agent: "<none>", took: awaitPod},
		"the gateway gave up":                {ctx: 200 * time.Millisecond, agent: "<none>", took: 200 * time.Millisecond},
		"terminating: the next pod on its IP doesn't answer for it": {
			before: func(id *Identity) { id.Upsert(running("a", "a", ip)); id.Upsert(terminating("a", "a")) },
			during: func(id *Identity) { id.Delete(terminating("a", "a")); id.Upsert(running("b", "b", ip)) }, agent: "<none>"},
		"terminating when authz started": {before: func(id *Identity) { id.Upsert(terminating("a", "a")) }, agent: "<none>"},
		"deleted: the next pod on its IP is waited for": {
			before: func(id *Identity) {
				id.Upsert(running("a", "a", ip))
				id.Upsert(terminating("a", "a"))
				id.Delete(terminating("a", "a"))
			},
			during: func(id *Identity) { id.Upsert(running("b", "b", ip)) }, agent: "b", took: 300 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				id, ctx := newID(), t.Context()
				if c.before != nil {
					c.before(id)
				}
				if c.during != nil {
					go func() { time.Sleep(300 * time.Millisecond); c.during(id) }()
				}
				if c.ctx > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, c.ctx)
					defer cancel()
				}
				if agent, took := awaited(ctx, id, ip); agent != c.agent || took != c.took {
					t.Errorf("%s after %s, want %s after %s", agent, took, c.agent, c.took)
				}
				time.Sleep(time.Second)
			})
		})
	}
}

// Unknown callers can't pile up: past maxAwaiting, they are refused at once, and a known one is still answered.
func TestIdentityAwaitIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := newID()
		id.Upsert(pod("a", "a-0", "a", "10.0.0.7", corev1.PodRunning))
		var wg sync.WaitGroup
		for range maxAwaiting {
			wg.Go(func() { id.Await(t.Context(), "10.0.0.9") })
		}
		synctest.Wait()
		if agent, took := awaited(t.Context(), id, "10.0.0.9"); agent != "<none>" || took != 0 {
			t.Errorf("one too many: %s after %s, want refused at once", agent, took)
		}
		if agent, took := awaited(t.Context(), id, "10.0.0.7"); agent != "a" || took != 0 {
			t.Errorf("a known pod meanwhile: %s after %s", agent, took)
		}
		wg.Wait()
		if _, took := awaited(t.Context(), id, "10.0.0.9"); took != awaitPod {
			t.Errorf("once they're gone: waited %s, want %s", took, awaitPod)
		}
	})
}
