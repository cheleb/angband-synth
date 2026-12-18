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
	}
	return false
}

// users lists the users, adds one by their GitHub handle, or approves, suspends or rejects one: an admin's, through angband-api, which refuses anyone
// else. With a kubeconfig, they're `kubectl get users`.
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
		fmt.Fprintln(w, "GITHUB\tACCOUNT\tSTATE\tSINCE\tID")
		for _, u := range l {
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\n", u.Github, u.GithubId, u.State, u.CreatedAt.Local().Format(time.DateTime), u.Id)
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
