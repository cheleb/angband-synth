package authz

import (
	"io"
	"log/slog"
	"testing"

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
