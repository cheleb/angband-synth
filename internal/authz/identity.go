package authz

import (
	"log/slog"
	"sync"

	corev1 "k8s.io/api/core/v1"
)

// AgentLabel is the pod label that names the agent a pod belongs to (the AgentGrant's name, in the pod's namespace).
const AgentLabel = "angband.io/agent"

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
	mu   sync.RWMutex
	byIP map[string]PodInfo
	log  *slog.Logger
}

func NewIdentity(log *slog.Logger) *Identity {
	return &Identity{byIP: map[string]PodInfo{}, log: log}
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
}

// Delete handles a delete event.
func (i *Identity) Delete(p *corev1.Pod) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.removeLocked(string(p.UID), "deleted")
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
