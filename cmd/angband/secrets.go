package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
)

// secretsArgs checks angband secrets' arguments: none (the list), or what to do with which.
func secretsArgs(pos []string) bool {
	return len(pos) == 0 || len(pos) == 2 && (pos[0] == "set" || pos[0] == "delete")
}

// secrets lists the user's personal secrets (never a value), stores or deletes one, through angband-api. Without it,
// an admin does it with scripts/store.sh.
func (c *cli) secrets(ctx context.Context, b backend, pos []string) int {
	a, ok := b.(api)
	if !ok {
		return c.fail(errors.New("angband secrets goes through angband-api (angband login); without it: scripts/store.sh put --user"))
	}
	if len(pos) == 0 {
		l, err := a.Secrets(ctx)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "SECRET\tSTORED")
		for _, s := range l {
			at := "-"
			if s.UpdatedAt != nil {
				at = s.UpdatedAt.Local().Format(time.DateTime)
			}
			fmt.Fprintf(w, "%s\t%s\n", s.Name, at)
		}
		_ = w.Flush()
		return 0
	}
	c.target(b)
	if pos[0] == "delete" {
		if err := a.DeleteSecret(ctx, pos[1]); err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "%s: deleted; agents lose it within about a minute\n", pos[1])
		return 0
	}
	v, err := c.secretValue(pos[1])
	if err == nil {
		err = a.PutSecret(ctx, pos[1], v)
	}
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "%s: stored; agents can use it within about a minute\n", pos[1])
	return 0
}

// secretValue reads a value from a prompt that doesn't echo, or from a pipe: never from the command line, which the
// shell's history and other processes see. The newline that ends it isn't part of it.
func (c *cli) secretValue(name string) (string, error) {
	var (
		b   []byte
		err error
	)
	if f, ok := c.stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprintf(c.stderr, "%s (not shown): ", name)
		b, err = term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(c.stderr)
	} else {
		b, err = io.ReadAll(io.LimitReader(c.stdin, 64<<10))
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimRight(string(b), "\r\n")
	if strings.TrimSpace(v) == "" {
		return "", errors.New("no value given: nothing stored")
	}
	return v, nil
}
