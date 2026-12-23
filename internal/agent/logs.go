package agent

import (
	"context"
	"time"
)

// Logs returns angband-authz's records for the agent since a time, in time order, read from its pods' logs: an
// admin's way (the kubeconfig's). A user reads their agents' decisions through angband-api, which reads them for the
// user's namespace only (plans/phase-8-api-and-web.md, decision 10).
func (c *Client) Logs(ctx context.Context, name string, since time.Time) (*Past, error) {
	cfg, err := LoadConfig(ctx, c.KC, c.Dyn, c.Namespace)
	if err != nil {
		return nil, err
	}
	return c.directLogs(ctx, cfg, name, since)
}

// Follow streams angband-authz's records for the agent after past, until ctx ends (as Logs).
func (c *Client) Follow(ctx context.Context, name string, past *Past, emit func(Decision)) error {
	cfg, err := LoadConfig(ctx, c.KC, c.Dyn, c.Namespace)
	if err != nil {
		return err
	}
	if err := c.directFollow(ctx, cfg, name, past, emit); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
