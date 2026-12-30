package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cheleb/angband-synth/internal/api/gen"
)

// googleVerb says whether angband organizations google adds or removes a project, not links an organization.
func googleVerb(pos []string) bool {
	return len(pos) == 3 && (pos[1] == "add" || pos[1] == "remove")
}

func googleOf(l *gen.GoogleLink) string {
	switch {
	case l == nil:
		return "-"
	case l.State == gen.GoogleLinkStateNone:
		return "none"
	}
	return deref(l.Name, "") + " (" + string(l.State) + ")"
}

// google lists the Google Cloud projects, adds or removes one, or links an organization to one (an admin's, through
// angband-api; plans/antigravity-harness.md, step 18e).
func (c *cli) google(ctx context.Context, b backend, a api, pos []string, project gen.GoogleCloudProjectNew, yes bool) int {
	switch {
	case len(pos) == 1:
		l, err := a.GoogleCloudProjects(ctx)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "GOOGLE CLOUD PROJECT\tSTATE\tMANAGED\tLINKED BY\tDETAIL")
		for _, p := range l {
			by := strings.Join(p.LinkedBy, ",")
			if by == "" {
				by = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%v\t%s\t%s\n", p.Name, p.State, p.Managed, by, deref(p.Detail, ""))
		}
		_ = w.Flush()
		if len(l) == 0 {
			fmt.Fprintln(c.stderr, "none yet: angband organizations google add, once its workload identity pool trusts this cluster (docs/guide/04-credential-sources.md)")
		}
		return 0
	case googleVerb(pos) && pos[1] == "add":
		if project.ProjectId == "" || project.ProjectNumber == "" || project.Pool == "" || project.Provider == "" {
			return c.fail(errors.New("google add: --project-id, --project-number, --pool and --provider, from its Google Cloud console"))
		}
		project.Name = pos[2]
		c.target(b)
		p, err := a.AddGoogleCloudProject(ctx, project)
		if err != nil {
			return c.fail(err)
		}
		return c.waitGoogle(ctx, a, p)
	case googleVerb(pos):
		if !yes && !c.confirm(fmt.Sprintf("remove the Google Cloud project %s? Its pool and roles stay in Google Cloud", pos[2])) {
			fmt.Fprintln(c.stderr, "angband: nothing changed")
			return 1
		}
		c.target(b)
		if err := a.RemoveGoogleCloudProject(ctx, pos[2]); err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "%s: removed. Its pool and roles stay in Google Cloud, for its admins to delete\n", pos[2])
		return 0
	}
	owner, name := pos[1], pos[2]
	if name == "none" {
		name = ""
	}
	// Linking opens the project to everyone already granted the organization's access there (decision 11).
	if name != "" {
		users, err := a.Users(ctx)
		if err != nil {
			return c.fail(err)
		}
		who := grantedOn(users, owner)
		if len(who) == 0 {
			fmt.Fprintf(c.stderr, "nobody is granted %s's access yet: angband users federated <who> %s agents|runs|both\n", owner, owner)
		} else {
			fmt.Fprintf(c.stderr, "already granted %s's access, so able to use %s, at its expense, at once: %s\n", owner, name, strings.Join(who, ", "))
			if !yes && !c.confirm(fmt.Sprintf("link %s to %s?", owner, name)) {
				fmt.Fprintln(c.stderr, "angband: nothing changed")
				return 1
			}
		}
	}
	c.target(b)
	o, err := a.SetOrganizationGoogle(ctx, owner, name)
	if err != nil {
		return c.fail(err)
	}
	if name == "" {
		fmt.Fprintf(c.stdout, "%s: linked to no Google Cloud project: no organization's Gemini access there\n", o.Owner)
	} else {
		fmt.Fprintf(c.stdout, "%s: its organization's Gemini access comes from %s\n", o.Owner, name)
	}
	return 0
}

// grantedOn are the active users granted the organization's access on owner, with what for.
func grantedOn(users []gen.User, owner string) []string {
	var out []string
	for _, u := range users {
		for _, f := range u.Federated {
			if strings.EqualFold(f.Owner, owner) && u.State == gen.UserStateActive {
				out = append(out, u.Github+" ("+strings.Trim(strings.TrimPrefix(federatedText([]gen.FederatedGrant{f}), f.Owner), "()")+")")
			}
		}
	}
	return out
}

// waitGoogle waits up to a minute for angband-authz's check of a project just added.
func (c *cli) waitGoogle(ctx context.Context, a api, p gen.GoogleCloudProject) int {
	fmt.Fprintf(c.stderr, "%s: added, angband-authz is asking Google…\n", p.Name)
	for deadline := time.Now().Add(time.Minute); p.State == gen.GoogleCloudProjectStateChecking && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return c.fail(ctx.Err())
		case <-time.After(2 * time.Second):
		}
		l, err := a.GoogleCloudProjects(ctx)
		if err != nil {
			return c.fail(err)
		}
		for _, x := range l {
			if x.Name == p.Name {
				p = x
			}
		}
	}
	detail := ""
	if p.Detail != nil {
		detail = " (" + *p.Detail + ")"
	}
	fmt.Fprintf(c.stdout, "%s: %s%s\n", p.Name, p.State, detail)
	if p.State != gen.GoogleCloudProjectStateReady {
		return 1
	}
	fmt.Fprintf(c.stdout, "link an organization to it: angband organizations google <org> %s\n", p.Name)
	return 0
}
