package authz

import (
	"regexp"
	"sync"

	corev1 "k8s.io/api/core/v1"
)

// AgentNamespaceLabel marks a namespace whose pods may be agents (plans/phase-7g-users.md, decision 4): the shared
// angband-agents and each user's angband-u-<id>. Only a cluster admin can label a namespace, so a pod elsewhere,
// whatever its labels and even with an AgentGrant next to it, is never an agent: its requests are denied.
const AgentNamespaceLabel = "angband.io/agents"

// DefaultAgentNamespaceSelector selects the agents' namespaces.
const DefaultAgentNamespaceSelector = AgentNamespaceLabel + "=true"

// UserLabel names the user an agents' namespace belongs to (its id, a UUID: decision 1 of 7g). The shared
// angband-agents has none. Its personal secrets are that user's values (decision 5).
const UserLabel = "angband.io/user"

// UserID is a user's id: a lowercase UUID. It is also a directory name (users/<id>/<KEY>), so nothing else is one.
var UserID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Namespaces is the set of agents' namespaces, each with its user ("" for none), fed by an informer on namespaces
// with that label. A new user's namespace is picked up without a restart.
type Namespaces struct {
	mu  sync.RWMutex
	set map[string]string
}

func NewNamespaces() *Namespaces { return &Namespaces{set: map[string]string{}} }

// Upsert handles an add or update event: a namespace that lost the label (the informer's selector then sends a
// delete) or is being deleted stops being trusted.
func (n *Namespaces) Upsert(ns *corev1.Namespace) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if ns.Labels[AgentNamespaceLabel] == "true" && ns.DeletionTimestamp == nil {
		user := ns.Labels[UserLabel]
		if !UserID.MatchString(user) {
			user = "" // no user, or not an id: no one's personal values
		}
		n.set[ns.Name] = user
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
	_, ok := n.set[name]
	return ok
}

// User is the user an agents' namespace belongs to: "" for none (angband-agents), or for a namespace that isn't one.
func (n *Namespaces) User(name string) string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.set[name]
}
