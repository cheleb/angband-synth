package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cheleb/angband-synth/internal/api/gen"
	"github.com/cheleb/angband-synth/internal/apiclient"
)

// version is the CLI's, sent to angband-api (Angband-Client), which may refuse one too old. Set at build time.
var version = "0.0.0-dev"

func clientHeader() string { return "angband-cli/" + version }

// apiURL is a URL as the login keeps it: no trailing slash, no /v1.
func apiURL(u string) string {
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(u), "/"), "/v1")
}

// backend is the way a user command goes: angband-api, logged in (or asked with --api); the kubeconfig only when a
// kubectl flag asks for it, an admin's way (break-glass: plans/phase-8-api-and-web.md, decision 14).
func (c *cli) backend() (backend, error) {
	if c.g.kubeconfigAsked() {
		if c.g.api != "" {
			return nil, errors.New("--api and --kubeconfig, --context or -n go different ways: choose one")
		}
		return c.kube()
	}
	l, err := apiclient.LoadLogin()
	if err != nil {
		return nil, err
	}
	if c.g.api != "" && (l == nil || apiURL(l.API) != apiURL(c.g.api)) {
		return nil, fmt.Errorf("not logged in to %s: angband login --api %s", apiURL(c.g.api), apiURL(c.g.api))
	}
	if l == nil {
		return nil, errors.New("not logged in: angband login --api https://<host> (an admin's kubeconfig: --kubeconfig, --context or -n)")
	}
	if time.Now().After(l.ExpiresAt) {
		return nil, fmt.Errorf("your login to %s expired at %s: angband login", l.API, l.ExpiresAt.Local().Format(time.RFC1123))
	}
	cl, err := l.Client(clientHeader())
	if err != nil {
		return nil, err
	}
	return api{Client: cl, login: l}, nil
}

func (c *cli) kube() (backend, error) {
	ac, err := c.client()
	if err != nil {
		return nil, err
	}
	return kube{Client: ac, context: c.ctx}, nil
}

// login runs GitHub's device flow through angband-api and saves the token; signup does the same for an account that
// isn't a user yet, which then waits for an admin. The API's URL, CA and address are the flags', else the saved login's.
func (c *cli) login(ctx context.Context, signup bool, caFile, address string) int {
	prev, err := apiclient.LoadLogin()
	if err != nil {
		return c.fail(err)
	}
	l := &apiclient.Login{API: apiURL(c.g.api), Address: address}
	if l.API == "" {
		if prev == nil {
			return c.fail(errors.New("which angband-api? --api https://<host>"))
		}
		l.API = apiURL(prev.API)
	}
	if prev != nil && apiURL(prev.API) == l.API {
		l.CA = prev.CA
		if l.Address == "" {
			l.Address = prev.Address
		}
	}
	if caFile != "" {
		b, err := os.ReadFile(caFile)
		if err != nil {
			return c.fail(fmt.Errorf("--ca: %w", err))
		}
		l.CA = string(b)
	}
	cl, err := l.Client(clientHeader())
	if err != nil {
		return c.fail(err)
	}
	flow := cl.Login
	if signup {
		flow = cl.SignUp
	}
	tok, err := flow(ctx, func(dl gen.DeviceLogin) {
		fmt.Fprintf(c.stderr, "Open %s and enter the code %s (before %s).\n", dl.VerificationUri, dl.UserCode,
			dl.ExpiresAt.Local().Format(time.Kitchen))
	})
	if err != nil {
		return c.fail(err)
	}
	l.Token, l.ExpiresAt, l.GitHub = tok.Token, tok.ExpiresAt, tok.User.Github
	if err := l.Save(); err != nil {
		return c.fail(err)
	}
	if tok.User.State == gen.UserStatePending {
		fmt.Fprintf(c.stdout, "you've asked to join %s as %s (%s): an admin has to approve you. Until then, angband status says so.\n", l.API, l.GitHub, tok.User.Id)
		return 0
	}
	fmt.Fprintf(c.stdout, "logged in to %s as %s, until %s\n", l.API, l.GitHub, l.ExpiresAt.Local().Format(time.RFC1123))
	return 0
}

// logout forgets the saved login.
func (c *cli) logout() int {
	l, err := apiclient.LoadLogin()
	if err != nil {
		return c.fail(err)
	}
	if _, err := apiclient.RemoveLogin(); err != nil {
		return c.fail(err)
	}
	if l == nil {
		fmt.Fprintln(c.stdout, "not logged in")
		return 0
	}
	fmt.Fprintf(c.stdout, "logged out of %s (%s)\n", l.API, l.GitHub)
	return 0
}
