package authz

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
)

// StatusLeaseName is the default Lease electing the AgentGrant status writer; the chart's Role names it.
const StatusLeaseName = "angband-authz-status"

// DefaultDrain is how long a stopping replica keeps serving after it reports not ready.
const DefaultDrain = 10 * time.Second

// drainThenStop stops the gRPC server without failing checks in flight or on their way. Envoy fails closed: a check
// refused because this replica stopped too early is a denied request. When ctx ends (SIGTERM):
//  1. the health service reports NOT_SERVING (the readiness probe fails; Shutdown also ignores later SERVING);
//  2. the server keeps answering for `drain`, while the endpoint's removal reaches the gateways (the pod is
//     already out of the EndpointSlice as soon as it's terminating; Envoy learns it through istiod);
//  3. GracefulStop: no new streams, the open ones finish.
func drainThenStop(ctx context.Context, drain time.Duration, hs *health.Server, g *grpc.Server, log *slog.Logger) {
	<-ctx.Done()
	hs.Shutdown()
	log.Info("stopping: not ready, still serving while the gateways update", "drain", drain.String())
	time.Sleep(drain)
	g.GracefulStop()
	log.Info("stopped")
}

// LeaderConfig is the leader election for status writes: one replica writes AgentGrant status, every replica
// decides. The Lease lives in the egress namespace.
type LeaderConfig struct {
	Client        kubernetes.Interface
	Namespace     string // the Lease's namespace
	Name          string // the Lease's name
	Identity      string // this replica (its pod name)
	LeaseDuration time.Duration
	RenewDeadline time.Duration
	RetryPeriod   time.Duration
	Log           *slog.Logger
}

func (c *LeaderConfig) defaults() {
	if c.LeaseDuration == 0 {
		c.LeaseDuration, c.RenewDeadline, c.RetryPeriod = 15*time.Second, 10*time.Second, 2*time.Second
	}
}

// RunLeaderElection contends for the Lease until ctx ends: onStart when this replica becomes the leader, onStop when
// it stops being one (lost, or ctx ended: the Lease is then released, so another replica takes over at once rather
// than after LeaseDuration). After a loss it contends again.
func RunLeaderElection(ctx context.Context, c LeaderConfig, onStart, onStop func()) {
	c.defaults()
	lock := &resourcelock.LeaseLock{
		Client:     c.Client.CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{Identity: c.Identity},
	}
	lock.LeaseMeta.Namespace, lock.LeaseMeta.Name = c.Namespace, c.Name
	for ctx.Err() == nil {
		le, err := leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
			Lock:            lock,
			LeaseDuration:   c.LeaseDuration,
			RenewDeadline:   c.RenewDeadline,
			RetryPeriod:     c.RetryPeriod,
			ReleaseOnCancel: true,
			Name:            c.Name,
			Callbacks: leaderelection.LeaderCallbacks{
				OnStartedLeading: func(context.Context) {
					c.Log.Info("status writer: leading", "lease", c.Namespace+"/"+c.Name, "identity", c.Identity)
					onStart()
				},
				OnStoppedLeading: func() {
					c.Log.Info("status writer: not leading", "lease", c.Namespace+"/"+c.Name, "identity", c.Identity)
					onStop()
				},
				OnNewLeader: func(id string) {
					if id != c.Identity {
						c.Log.Info("status writer: another replica leads", "leader", id)
					}
				},
			},
		})
		if err != nil {
			c.Log.Error("leader election misconfigured: this replica never writes status", "err", err)
			return
		}
		le.Run(ctx) // returns when leadership is lost or ctx ends
	}
}
