package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// repositoriesArgs checks angband repositories' arguments: none (the list), or what to do and to which repository;
// a trigger's command comes after --.
func repositoriesArgs(pos, tail []string) bool {
	if len(pos) == 0 {
		return len(tail) == 0
	}
	switch pos[0] {
	case "declare", "remove":
		return len(pos) == 2 && len(tail) == 0
	case "trigger":
		return len(pos) == 3 && len(tail) > 0
	case "untrigger":
		return len(pos) == 3 && len(tail) == 0
	}
	return false
}

// repositories lists the declared repositories, declares or removes one, or sets or removes one of its triggers,
// through angband-api, which checks with GitHub who asks. With a kubeconfig, they're `kubectl get repositories`.
func (c *cli) repositories(ctx context.Context, b backend, pos, tail []string, profile, runAs string, yes bool) int {
	a, ok := b.(api)
	if !ok {
		return c.fail(errors.New("angband repositories goes through angband-api (angband login); with a kubeconfig: kubectl get repositories"))
	}
	if len(pos) == 0 {
		l, err := a.Repositories(ctx)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "REPOSITORY\tDECLARED BY\tSTATE\tLABEL\tPROFILE\tRUNS AS")
		for _, r := range l {
			by := "-"
			if r.DeclaredBy != nil {
				by = *r.DeclaredBy
			}
			if len(r.Triggers) == 0 {
				fmt.Fprintf(w, "%s\t%s\t%s\t-\t-\t-\n", r.Repository, by, r.State)
			}
			for _, t := range r.Triggers {
				p, as := t.Profile, ""
				if p == nil {
					p = r.Profile
				}
				if p == nil {
					p = new(string)
				}
				if t.RunAs != nil {
					as = string(*t.RunAs)
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Repository, by, r.State, t.Label, *p, as)
			}
		}
		_ = w.Flush()
		for _, r := range l {
			if r.Detail != nil {
				fmt.Fprintf(c.stderr, "%s: %s\n", r.Repository, *r.Detail)
			}
		}
		return 0
	}
	owner, repo, err := agent.ParseRepo(pos[1])
	if err != nil {
		return c.fail(err)
	}
	c.target(b)
	switch pos[0] {
	case "declare":
		r, err := a.DeclareRepository(ctx, gen.RepositoryDeclaration{Repository: pos[1], Triggers: []gen.RepositoryTrigger{}})
		if err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "%s: declared; add what its labels start: angband repositories trigger %s <label> --profile <profile> -- <command…>\n", r.Repository, r.Repository)
		return 0
	case "remove":
		if !yes && !c.confirm(fmt.Sprintf("remove %s? Its labels start nothing any more; runs already started go on", pos[1])) {
			fmt.Fprintln(c.stderr, "angband: nothing changed")
			return 1
		}
		if err := a.RemoveRepository(ctx, owner, repo); err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "%s: removed\n", pos[1])
		return 0
	}
	// One trigger: the others stay as they are.
	l, err := a.Repositories(ctx)
	if err != nil {
		return c.fail(err)
	}
	i := slices.IndexFunc(l, func(r gen.DeclaredRepository) bool { return strings.EqualFold(r.Repository, pos[1]) })
	if i < 0 {
		return c.fail(fmt.Errorf("%s isn't declared: angband repositories declare %s", pos[1], pos[1]))
	}
	label := pos[2]
	up := gen.RepositoryTriggers{Profile: l[i].Profile, Triggers: l[i].Triggers}
	at := slices.IndexFunc(up.Triggers, func(t gen.RepositoryTrigger) bool { return t.Label == label })
	done := "starts nothing any more"
	if pos[0] == "untrigger" {
		if at < 0 {
			return c.fail(fmt.Errorf("%s has no trigger %s", l[i].Repository, label))
		}
		up.Triggers = slices.Delete(up.Triggers, at, at+1)
	} else {
		t := gen.RepositoryTrigger{Label: label, Command: tail}
		if profile != "" {
			t.Profile = &profile
		}
		if runAs != "" {
			t.RunAs = new(gen.TriggerRunAs(runAs))
		}
		if at < 0 {
			up.Triggers = append(up.Triggers, t)
		} else {
			up.Triggers[at] = t
		}
		done = "starts a run, once the repository is watched: angband repositories"
	}
	if _, err := a.UpdateRepository(ctx, owner, repo, up); err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "%s: label %s %s\n", l[i].Repository, label, done)
	return 0
}
