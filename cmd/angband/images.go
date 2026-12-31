package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

func imagesArgs(pos []string) bool {
	return len(pos) == 0 || len(pos) == 2 && (pos[0] == "add" || pos[0] == "inspect" || pos[0] == "remove")
}

// images lists the images agents may run, or adds one, has one inspected again, or removes one: an admin's, through
// angband-api (plans/agent-image-list.md, step A).
func (c *cli) images(ctx context.Context, b backend, pos []string, yes bool) int {
	a, ok := b.(api)
	if !ok {
		return c.fail(errors.New("angband images goes through angband-api (angband login); with a kubeconfig: kubectl get agentimages"))
	}
	if len(pos) == 0 {
		return c.listImages(ctx, a)
	}
	if pos[0] == "add" {
		c.target(b)
		i, err := a.AddAgentImage(ctx, pos[1])
		if err != nil {
			return c.fail(err)
		}
		return c.waitImage(ctx, a, i)
	}
	i, err := findImage(ctx, a, pos[1])
	if err != nil {
		return c.fail(err)
	}
	if pos[0] == "inspect" {
		c.target(b)
		if i, err = a.InspectAgentImage(ctx, i.Name); err != nil {
			return c.fail(err)
		}
		return c.waitImage(ctx, a, i)
	}
	if !yes && !c.confirm(fmt.Sprintf("remove %s? Agents that run it go on", i.Image)) {
		fmt.Fprintln(c.stderr, "angband: nothing changed")
		return 1
	}
	c.target(b)
	if err := a.RemoveAgentImage(ctx, i.Name); err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "%s: removed\n", i.Image)
	return 0
}

func (c *cli) listImages(ctx context.Context, a api) int {
	l, err := a.AgentImages(ctx)
	if err != nil {
		return c.fail(err)
	}
	joined := func(s []string) string { return cmp.Or(strings.Join(s, ","), "-") }
	w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "IMAGE\tSTATE\tHARNESSES\tPROFILES\tMANAGED\tDETAIL")
	for _, i := range l.Images {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%v\t%s\n", i.Image, i.State, joined(deref(i.Harnesses, nil)), joined(i.Profiles), i.Managed, deref(i.Detail, ""))
	}
	_ = w.Flush()
	for _, u := range l.Unlisted {
		so := ""
		if l.Enforced {
			so = ", so no agent starts there"
		}
		fmt.Fprintf(c.stderr, "not in the list: %s, the image of %s%s: angband images add %s\n", u.Image, strings.Join(u.Profiles, ", "), so, u.Image)
	}
	return 0
}

// findImage is an image of the list, by any name it goes by.
func findImage(ctx context.Context, a api, image string) (gen.AgentImage, error) {
	full, err := agent.FullImage(image)
	if err != nil {
		return gen.AgentImage{}, err
	}
	l, err := a.AgentImages(ctx)
	if err != nil {
		return gen.AgentImage{}, err
	}
	for _, i := range l.Images {
		if i.Image == full || i.Name == image {
			return i, nil
		}
	}
	return gen.AgentImage{}, fmt.Errorf("no image %s in the list: angband images", full)
}

// waitImage waits for the end of an inspection, which pulls the image first.
func (c *cli) waitImage(ctx context.Context, a api, i gen.AgentImage) int {
	fmt.Fprintf(c.stderr, "%s: looking for the harnesses it has…\n", i.Image)
	for deadline := time.Now().Add(12 * time.Minute); i.State == gen.AgentImageStateInspecting && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return c.fail(ctx.Err())
		case <-time.After(time.Second):
		}
		l, err := a.AgentImages(ctx)
		if err != nil {
			return c.fail(err)
		}
		for _, x := range l.Images {
			if x.Name == i.Name {
				i = x
			}
		}
	}
	if i.State != gen.AgentImageStateReady {
		fmt.Fprintf(c.stdout, "%s: %s (%s)\n", i.Image, i.State, deref(i.Detail, "not done yet: angband images"))
		return 1
	}
	fmt.Fprintf(c.stdout, "%s: ready, with %s\n", i.Image, strings.Join(deref(i.Harnesses, nil), ", "))
	return 0
}
