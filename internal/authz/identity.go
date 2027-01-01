package authz

import (
	"context"
	"log/slog"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// AgentLabel is the pod label that names the agent a pod belongs to (the AgentGrant's name, in the pod's namespace).
const AgentLabel = "angband.io/agent"

// A pod may send its first request before its Running event gets here: Await gives the event awaitPod to come.
// At most maxAwaiting requests wait at once, so unknown callers can't pile up; the others are refused at once.
const (
	awaitPod    = time.Second
	maxAwaiting = 100
)

// PodInfo identifies the pod behind a source IP.
type PodInfo struct {
	UID       string
	Namespace string
	Name      string
	Agent     string
}

// Identity maps pod IPs to pods. Only Running, non-terminating pods with an IP are mapped.
// Removals are keyed by UID, so a stale event for an old pod never evicts a new pod reusing its IP.
type Identity struct {
	mu       sync.RWMutex
	byIP     map[string]PodInfo
	leaving  map[string]string // IP → UID of a terminating pod, which may still send requests until it's deleted
	mapped   chan struct{}     // closed, and replaced, when a pod is mapped
	awaiting int
	log      *slog.Logger
}

func NewIdentity(log *slog.Logger) *Identity {
	return &Identity{byIP: map[string]PodInfo{}, leaving: map[string]string{}, mapped: make(chan struct{}), log: log}
}

func usable(p *corev1.Pod) bool {
	return p.Status.PodIP != "" && p.Status.Phase == corev1.PodRunning && p.DeletionTimestamp == nil
}

// Upsert handles an add or update event.
func (i *Identity) Upsert(p *corev1.Pod) {
	uid := string(p.UID)
	i.mu.Lock()
	defer i.mu.Unlock()
	if !usable(p) {
		i.removeLocked(uid, "not running or terminating")
		// Its containers may still run, and its IP is still its own, unless another pod has it already.
		if ip := p.Status.PodIP; ip != "" && p.Status.Phase == corev1.PodRunning {
			if _, taken := i.byIP[ip]; !taken {
				i.leaving[ip] = uid
			}
		} else {
			i.leftLocked(uid)
		}
		return
	}
	ip := p.Status.PodIP
	// The same pod may have moved IP (rare): drop its old entries.
	for oldIP, info := range i.byIP {
		if info.UID == uid && oldIP != ip {
			delete(i.byIP, oldIP)
		}
	}
	if prev, ok := i.byIP[ip]; ok && prev.UID != uid {
		i.log.Info("ip reassigned", "ip", ip, "old_pod", prev.Name, "old_agent", prev.Agent, "pod", p.Name, "agent", p.Labels[AgentLabel])
	}
	info := PodInfo{UID: uid, Namespace: p.Namespace, Name: p.Name, Agent: p.Labels[AgentLabel]}
	if cur, ok := i.byIP[ip]; !ok || cur != info {
		i.log.Info("pod mapped", "ip", ip, "pod", p.Name, "agent", info.Agent)
	}
	i.byIP[ip] = info
	delete(i.leaving, ip)
	close(i.mapped)
	i.mapped = make(chan struct{})
}

// Delete handles a delete event.
func (i *Identity) Delete(p *corev1.Pod) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.removeLocked(string(p.UID), "deleted")
	i.leftLocked(string(p.UID))
}

func (i *Identity) leftLocked(uid string) {
	for ip, u := range i.leaving {
		if u == uid {
			delete(i.leaving, ip)
		}
	}
}

func (i *Identity) removeLocked(uid, why string) {
	for ip, info := range i.byIP {
		if info.UID == uid {
			delete(i.byIP, ip)
			i.log.Info("pod removed", "ip", ip, "pod", info.Name, "agent", info.Agent, "why", why)
		}
	}
}

// Lookup returns the pod currently mapped to ip.
func (i *Identity) Lookup(ip string) (PodInfo, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	info, ok := i.byIP[ip]
	return info, ok
}

// Await is Lookup, but gives a pod that isn't known yet a moment to be. A terminating pod's IP doesn't wait: the
// next pod to get that IP would answer for it.
func (i *Identity) Await(ctx context.Context, ip string) (PodInfo, bool) {
	if info, ok := i.Lookup(ip); ok || ip == "" {
		return info, ok
	}
	i.mu.Lock()
	if _, leaving := i.leaving[ip]; leaving || i.awaiting >= maxAwaiting {
		info, ok := i.byIP[ip]
		i.mu.Unlock()
		return info, ok
	}
	i.awaiting++
	i.mu.Unlock()
	defer func() {
		i.mu.Lock()
		i.awaiting--
		i.mu.Unlock()
	}()

	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, awaitPod)
	defer cancel()
	for {
		i.mu.RLock()
		info, ok := i.byIP[ip]
		mapped := i.mapped
		i.mu.RUnlock()
		if ok {
			i.log.Info("waited for the pod", "ip", ip, "pod", info.Name, "agent", info.Agent, "took_ms", time.Since(start).Milliseconds())
			return info, true
		}
		select {
		case <-mapped:
		case <-ctx.Done():
			return PodInfo{}, false
		}
	}
}
