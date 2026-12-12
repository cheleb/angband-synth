package authz

import (
	"maps"
	"slices"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// PersonalValues are the personal secrets' values (plans/phase-7g-users.md, decision 5): for each key, each user's
// own. They come from the Secrets of their own namespace (one per user and key, synced from the store by External
// Secrets), through an informer: a new user's value, or a changed one, needs no restart and no mounted volume
// (phase 8, step 5b).
type PersonalValues struct {
	mu  sync.RWMutex
	set map[string]personalValue // by the Secret's name
}

type personalValue struct{ user, key, value string }

func NewPersonalValues() *PersonalValues {
	return &PersonalValues{set: map[string]personalValue{}}
}

// personalSecret is the user and key a Secret is for: its one key, and a name that says the same (angband-user-<id>-
// <key>). Anything else in the namespace is no one's value.
func personalSecret(s *corev1.Secret) (personalValue, bool) {
	rest, ok := strings.CutPrefix(s.Name, "angband-user-")
	if !ok || len(rest) < 36 || !UserID.MatchString(rest[:36]) || len(s.Data) != 1 {
		return personalValue{}, false
	}
	for k, v := range s.Data {
		if v1alpha1.UserSecretName(rest[:36], k) == s.Name {
			return personalValue{user: rest[:36], key: k, value: string(v)}, true
		}
	}
	return personalValue{}, false
}

// Upsert handles an add or update event. It returns the key whose values changed ("": none).
func (p *PersonalValues) Upsert(s *corev1.Secret) string {
	v, ok := personalSecret(s)
	if !ok {
		return p.Delete(s.Name)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.set[s.Name] == v {
		return ""
	}
	p.set[s.Name] = v
	return v.key
}

// Delete handles a delete event. It returns the key whose values changed ("": none).
func (p *PersonalValues) Delete(name string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.set[name]
	if !ok {
		return ""
	}
	delete(p.set, name)
	return v.key
}

// Values are a personal secret's values, by user id.
func (p *PersonalValues) Values(key string) map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := map[string]string{}
	for _, v := range p.set {
		if v.key == key {
			out[v.user] = v.value
		}
	}
	return out
}

// pending collects the keys that changed between two reloads of the catalog: many Secrets arriving together (the
// start, a store that comes back) are one reload.
type pending struct {
	mu   sync.Mutex
	keys map[string]bool
	wake chan struct{}
}

func newPending() *pending { return &pending{keys: map[string]bool{}, wake: make(chan struct{}, 1)} }

func (p *pending) add(key string) {
	if key == "" {
		return
	}
	p.mu.Lock()
	p.keys[key] = true
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *pending) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := slices.Sorted(maps.Keys(p.keys))
	clear(p.keys)
	return out
}
