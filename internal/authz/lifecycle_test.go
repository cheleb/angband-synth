package authz

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"k8s.io/client-go/kubernetes/fake"
)


// After ctx ends: NOT_SERVING at once, still answering during the drain, then stopped.
func TestDrainThenStop(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer()
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(g, hs)
	served := make(chan time.Time, 1)
	go func() { _ = g.Serve(lis); served <- time.Now() }()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	hc := healthpb.NewHealthClient(conn)
	check := func() (healthpb.HealthCheckResponse_ServingStatus, error) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		r, err := hc.Check(ctx, &healthpb.HealthCheckRequest{})
		return r.GetStatus(), err
	}
	if st, err := check(); err != nil || st != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("before: %v %v", st, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	const drain = 500 * time.Millisecond
	go drainThenStop(ctx, drain, hs, g, quiet())
	start := time.Now()
	cancel()

	// During the drain: answers (so checks in flight or on their way succeed), but reports not ready.
	time.Sleep(100 * time.Millisecond)
	if st, err := check(); err != nil || st != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("during the drain: %v %v, want NOT_SERVING and no error", st, err)
	}
	// A later SERVING (the cache-sync goroutine finishing late) must not undo it.
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	if st, _ := check(); st != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("SERVING after shutdown was accepted: %v", st)
	}

	select {
	case at := <-served:
		if d := at.Sub(start); d < drain {
			t.Fatalf("stopped after %v, before the drain (%v) ended", d, drain)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not stopped after the drain")
	}
}

// Two replicas: exactly one leads; when it stops (SIGTERM), it releases the Lease and the other takes over quickly.
func TestLeaderElectionOneWriterAndHandover(t *testing.T) {
	client := fake.NewClientset()
	var mu sync.Mutex
	leading := map[string]bool{}
	var maxLeaders atomic.Int32
	count := func() int {
		n := 0
		for _, l := range leading {
			if l {
				n++
			}
		}
		return n
	}
	start := func(id string) context.CancelFunc {
		ctx, cancel := context.WithCancel(context.Background())
		cfg := LeaderConfig{Client: client, Namespace: "egress", Name: "angband-authz-status", Identity: id,
			LeaseDuration: 2 * time.Second, RenewDeadline: time.Second, RetryPeriod: 100 * time.Millisecond, Log: quiet()}
		go RunLeaderElection(ctx, cfg,
			func() {
				mu.Lock()
				defer mu.Unlock()
				leading[id] = true
				if n := int32(count()); n > maxLeaders.Load() {
					maxLeaders.Store(n)
				}
			},
			func() { mu.Lock(); leading[id] = false; mu.Unlock() })
		return cancel
	}
	leader := func() string {
		mu.Lock()
		defer mu.Unlock()
		for id, l := range leading {
			if l {
				return id
			}
		}
		return ""
	}
	waitLeader := func(not string, within time.Duration) string {
		deadline := time.Now().Add(within)
		for time.Now().Before(deadline) {
			if l := leader(); l != "" && l != not {
				return l
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("no leader (other than %q) within %v", not, within)
		return ""
	}

	stops := map[string]context.CancelFunc{"a": start("a"), "b": start("b")}
	defer func() {
		for _, s := range stops {
			s()
		}
	}()
	first := waitLeader("", 3*time.Second)
	time.Sleep(500 * time.Millisecond) // several retry periods: the other must not lead too
	if n := maxLeaders.Load(); n != 1 {
		t.Fatalf("%d replicas led at once", n)
	}

	stops[first]()
	t0 := time.Now()
	second := waitLeader(first, 3*time.Second)
	// Released, not expired: well under the 2 s lease duration.
	if d := time.Since(t0); d > 1500*time.Millisecond {
		t.Fatalf("takeover took %v: the Lease wasn't released", d)
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	stillFirst := leading[first]
	mu.Unlock()
	if stillFirst || second == first {
		t.Fatalf("the stopped replica still leads")
	}
	if n := maxLeaders.Load(); n != 1 {
		t.Fatalf("%d replicas led at once", n)
	}
}
