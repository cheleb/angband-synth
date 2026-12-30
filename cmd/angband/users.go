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

// usersArgs checks angband users' arguments: none (the list), or what to do and to whom.
func usersArgs(pos []string) bool {
	switch len(pos) {
	case 0:
		return true
	case 2:
		return pos[0] == "add" || pos[0] == "approve" || pos[0] == "suspend" || pos[0] == "reject"
	case 4:
		_, ok := federatedCovers[pos[3]]
		return pos[0] == "federated" && ok || pos[0] == "organizations" && (pos[3] == "grant" || pos[3] == "revoke")
	}
	return false
}

// federatedCovers is what angband users federated may grant: agents, runs, both, or none (taken back).
var federatedCovers = map[string][2]bool{"agents": {true, false}, "runs": {false, true}, "both": {true, true}, "none": {false, false}}

// federatedText is a user's grants of the organization's Claude and Gemini access, for the list: org(agents,runs), or -.
func federatedText(l []gen.FederatedGrant) string {
	if len(l) == 0 {
		return "-"
	}
	out := make([]string, 0, len(l))
	for _, g := range l {
		var what []string
		if g.Agents {
			what = append(what, "agents")
		}
		if g.Runs {
			what = append(what, "runs")
		}
		out = append(out, g.Owner+"("+strings.Join(what, ",")+")")
	}
	return strings.Join(out, " ")
}

// organizationsText is the organizations a user is granted, for the list, or -.
func organizationsText(l []string) string {
	if len(l) == 0 {
		return "-"
	}
	return strings.Join(l, ",")
}

// users lists the users, adds one by their GitHub handle, or approves, suspends or rejects one, or grants one a
// GitHub organization to work in, or the
// organization's Claude and Gemini access in a GitHub organization: an admin's, through angband-api, which refuses anyone else.
// With a kubeconfig, they're `kubectl get users`.
func (c *cli) users(ctx context.Context, b backend, pos []string, yes bool) int {
	a, ok := b.(api)
	if !ok {
		return c.fail(errors.New("angband users goes through angband-api (angband login); with a kubeconfig: kubectl get users"))
	}
	if len(pos) == 2 && pos[0] == "add" {
		c.target(b)
		u, err := a.AddUser(ctx, pos[1])
		if err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "%s (GitHub account %d): %s\n", u.Github, u.GithubId, u.State)
		return 0
	}
	l, err := a.Users(ctx)
	if err != nil {
		return c.fail(err)
	}
	if len(pos) == 0 {
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "GITHUB\tACCOUNT\tSTATE\tSINCE\tORGANIZATIONS\tFEDERATED\tID")
		for _, u := range l {
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\t%s\n", u.Github, u.GithubId, u.State, u.CreatedAt.Local().Format(time.DateTime), organizationsText(u.Organizations), federatedText(u.Federated), u.Id)
		}
		_ = w.Flush()
		return 0
	}
	u, err := findUser(l, pos[1])
	if err != nil {
		return c.fail(err)
	}
	c.target(b)
	var done string
	switch pos[0] {
	case "approve":
		done, err = "active", a.SetUserState(ctx, u.Id.String(), gen.UserUpdateStateActive)
	case "suspend":
		if !yes && !c.confirm(fmt.Sprintf("suspend %s (%s)? They're refused from their next call; their agents stay", u.Github, u.Id)) {
			fmt.Fprintln(c.stderr, "angband: nothing changed")
			return 1
		}
		done, err = "suspended", a.SetUserState(ctx, u.Id.String(), gen.UserUpdateStateSuspended)
	case "reject":
		done, err = "rejected", a.RejectUser(ctx, u.Id.String())
	case "organizations":
		if pos[3] == "grant" {
			done, err = "granted "+pos[2], a.GrantUserOrganization(ctx, u.Id.String(), pos[2])
		} else {
			done, err = "no longer granted "+pos[2]+", nor the organization's access there", a.RevokeUserOrganization(ctx, u.Id.String(), pos[2])
		}
	case "federated":
		cov := federatedCovers[pos[3]]
		done, err = "the organization's access in "+pos[2]+": "+pos[3], a.SetUserFederated(ctx, u.Id.String(), pos[2], cov[0], cov[1])
	}
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "%s (GitHub account %d): %s\n", u.Github, u.GithubId, done)
	return 0
}

// findUser is the user an admin names, by GitHub handle (ignoring case) or id. A handle two users have is neither.
func findUser(l []gen.User, who string) (gen.User, error) {
	var found []gen.User
	for _, u := range l {
		if u.Id.String() == who {
			return u, nil
		}
		if strings.EqualFold(u.Github, who) {
			found = append(found, u)
		}
	}
	switch len(found) {
	case 0:
		return gen.User{}, fmt.Errorf("no user %s: angband users", who)
	case 1:
		return found[0], nil
	}
	return gen.User{}, fmt.Errorf("%d users are %s: give an id (angband users)", len(found), who)
}
