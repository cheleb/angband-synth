// Package controller is angband-controller (plans/phase-7d-triggers.md): it polls GitHub for open issues carrying a
// trigger label, checks who put the label on and that the issue wasn't edited since, claims the issue by swapping
// the label, starts a run (internal/agent) and reports its end on the issue. It never holds a credential: its GitHub
// calls go through the egress gateway with a placeholder, like an agent's.
package controller

import (
	"fmt"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/cheleb/angband-synth/internal/trigger"
)

// The labels the controller puts on an issue as its run goes.
const (
	LabelRunning = "angband:running"
	LabelDone    = "angband:done"
	LabelFailed  = "angband:failed"
	// MaxTask is the most text (title, blank line, body) a run's task may hold.
	MaxTask = 32 << 10
	// MinPollInterval keeps a few watched repositories well within the installation's API limit.
	MinPollInterval = 15 * time.Second
)

// SubscriptionSecret is a person's Claude subscription (internal/trigger).
const SubscriptionSecret = trigger.SubscriptionSecret

// Config is the controller's ConfigMap (deploy/charts/angband, controller.* in the values). What it watches isn't in
// it: that's the cluster's Repository objects (repositories.go).
type Config struct {
	PollInterval string `json:"pollInterval"`
	MaxRuns      int    `json:"maxRuns"`
	// Deadline, if set, is the runs' deadline (default: the agents' ConfigMap's).
	Deadline string `json:"deadline,omitempty"`
	// AllowPersonal lets a run use its labeller's subscription (their preference, or the cluster's default since step
	// 15d): whether the subscription's terms allow it is the cluster admin's call. Without it, such a run is refused.
	AllowPersonal bool `json:"allowPersonal,omitempty"`
}

// Interval is the polling interval.
func (c *Config) Interval() time.Duration {
	d, _ := time.ParseDuration(c.PollInterval) // checked by ParseConfig
	return d
}

// ParseConfig reads and checks the controller's configuration.
func ParseConfig(data []byte) (*Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return nil, fmt.Errorf("controller config: %w", err)
	}
	if d, err := time.ParseDuration(c.PollInterval); err != nil || d < MinPollInterval {
		return nil, fmt.Errorf("controller config: pollInterval %q: want a duration of at least %s", c.PollInterval, MinPollInterval)
	}
	if c.MaxRuns < 1 {
		return nil, fmt.Errorf("controller config: maxRuns %d: want at least 1", c.MaxRuns)
	}
	if c.Deadline != "" {
		if d, err := time.ParseDuration(c.Deadline); err != nil || d <= 0 {
			return nil, fmt.Errorf("controller config: deadline %q: want a positive duration", c.Deadline)
		}
	}
	return &c, nil
}
