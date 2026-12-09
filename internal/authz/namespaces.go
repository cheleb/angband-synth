package authz

import (
	"sync"

	corev1 "k8s.io/api/core/v1"
)

// AgentNamespaceLabel marks a namespace whose pods may be agents (plans/phase-7g-users.md, decision 4): the shared
// angband-agents and each user's angband-u-<id>. Only a cluster admin can label a namespace, so a pod elsewhere,
// whatever its labels and even with an AgentGrant next to it, is never an agent: its requests are denied.
const AgentNamespaceLabel = "angband.io/agents"

// DefaultAgentNamespaceSelector selects the agents' namespaces.
const DefaultAgentNamespaceSelector = AgentNamespaceLabel + "=true"

// Namespaces is the set of agents' namespaces, fed by an informer on namespaces with that label. A new user's
// namespace is picked up without a restart.
type Namespaces struct {
	mu  sync.RWMutex
	set map[string]bool
}

func NewNamespaces() *Namespaces { return &Namespaces{set: map[string]bool{}} }

// Upsert handles an add or update event: a namespace that lost the label (the informer's selector then sends a
// delete) or is being deleted stops being trusted.
func (n *Namespaces) Upsert(ns *corev1.Namespace) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if ns.Labels[AgentNamespaceLabel] == "true" && ns.DeletionTimestamp == nil {
		n.set[ns.Name] = true
	} else {
		delete(n.set, ns.Name)
	}
}

// Delete handles a delete event.
func (n *Namespaces) Delete(name string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.set, name)
}

// Has says whether name is an agents' namespace.
func (n *Namespaces) Has(name string) bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.set[name]
}
