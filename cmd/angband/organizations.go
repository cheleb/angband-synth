package main

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cheleb/angband-synth/internal/api/gen"
)

// organizationsArgs checks angband organizations' arguments: none (the list), add or remove and an organization,
// accept, an organization and a user (plans/organization-requests.md), anthropic alone (the Anthropic organizations), anthropic add or remove and a name (step 17e), or anthropic, an
// organization and a name or none; google, the same (step 18e).
func organizationsArgs(pos []string) bool {
	return len(pos) == 0 || len(pos) == 3 && pos[0] == "accept" || len(pos) == 2 && (pos[0] == "add" || pos[0] == "remove") ||
		(len(pos) == 1 || len(pos) == 3) && (pos[0] == "anthropic" || pos[0] == "google")
}

// anthropicVerb says whether angband organizations anthropic adds or removes one, not links an organization: an
// organization named add or remove is linked through the web UI.
func anthropicVerb(pos []string) bool {
	return len(pos) == 3 && pos[0] == "anthropic" && (pos[1] == "add" || pos[1] == "remove")
}

// anthropicOf is an organization's link as the list says it.
func anthropicOf(l *gen.AnthropicLink) string {
	switch {
	case l == nil:
		return "-"
	case l.State == gen.AnthropicLinkStateNone:
		return "none"
	}
	return deref(l.Name, "") + " (" + string(l.State) + ")"
}

// organizations lists the GitHub organizations Angband works in, onboards one, or removes one onboarded here: an
// admin's, through angband-api (plans/several-organizations.md, step 14e).
func (c *cli) organizations(ctx context.Context, b backend, pos []string, appName string, anth gen.AnthropicOrganizationNew, project gen.GoogleCloudProjectNew, yes bool) int {
	a, ok := b.(api)
	if !ok {
		return c.fail(errors.New("angband organizations goes through angband-api (angband login); with a kubeconfig: kubectl get githubinstallations"))
	}
	switch {
	case len(pos) > 0 && pos[0] == "google":
		return c.google(ctx, b, a, pos, project, yes)
	case len(pos) == 0:
		l, err := a.Organizations(ctx)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ORGANIZATION\tSTATE\tMANAGED\tAPP\tINSTALLATION\tANTHROPIC\tGOOGLE\tDETAIL")
		for _, o := range l {
			fmt.Fprintf(w, "%s\t%s\t%v\t%s\t%s\t%s\t%s\t%s\n", o.Owner, o.State, o.Managed, deref(o.App, "-"), deref(o.InstallationId, "-"),
				anthropicOf(o.Anthropic), googleOf(o.Google), deref(o.Detail, ""))
		}
		_ = w.Flush()
		return 0
	case pos[0] == "accept":
		l, err := a.Users(ctx)
		if err != nil {
			return c.fail(err)
		}
		u, err := findUser(l, pos[2])
		if err != nil {
			return c.fail(err)
		}
		c.target(b)
		o, err := a.ApproveOrganization(ctx, pos[1], u.Id.String())
		if err != nil {
			return c.fail(err)
		}
		until := ""
		if o.ExpiresAt != nil {
			until = " until " + o.ExpiresAt.Local().Format(time.DateTime)
		}
		fmt.Fprintf(c.stdout, "%s: %s may onboard it%s, as an owner of it on GitHub: angband organizations add %s\n", o.Owner, u.Github, until, o.Owner)
		return 0
	case pos[0] == "anthropic" && len(pos) == 1:
		l, err := a.AnthropicOrganizations(ctx)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ANTHROPIC ORGANIZATION\tSTATE\tMANAGED\tLINKED BY\tDETAIL")
		for _, o := range l {
			fmt.Fprintf(w, "%s\t%s\t%v\t%s\t%s\n", o.Name, o.State, o.Managed, map[bool]string{true: "-", false: strings.Join(o.LinkedBy, ",")}[len(o.LinkedBy) == 0],
				deref(o.Detail, ""))
		}
		_ = w.Flush()
		if len(l) == 0 {
			fmt.Fprintln(c.stderr, "none yet: angband organizations anthropic add, once its federation rule trusts this cluster (docs/guide/04-credential-sources.md)")
		}
		return 0
	case anthropicVerb(pos) && pos[1] == "add":
		if anth.OrganizationId == "" || anth.FederationRuleId == "" {
			return c.fail(errors.New("anthropic add: --organization-id and --federation-rule, from its Anthropic Console"))
		}
		anth.Name = pos[2]
		c.target(b)
		o, err := a.AddAnthropicOrganization(ctx, anth)
		if err != nil {
			return c.fail(err)
		}
		return c.waitAnthropic(ctx, a, o)
	case anthropicVerb(pos):
		if !yes && !c.confirm(fmt.Sprintf("remove the Anthropic organization %s? Its federation rule stays in its Anthropic Console", pos[2])) {
			fmt.Fprintln(c.stderr, "angband: nothing changed")
			return 1
		}
		c.target(b)
		if err := a.RemoveAnthropicOrganization(ctx, pos[2]); err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "%s: removed. Its federation rule stays in its Anthropic Console, for its admins to delete\n", pos[2])
		return 0
	case pos[0] == "anthropic":
		name := pos[2]
		if name == "none" {
			name = ""
		}
		c.target(b)
		o, err := a.SetOrganizationAnthropic(ctx, pos[1], name)
		if err != nil {
			return c.fail(err)
		}
		if name == "" {
			fmt.Fprintf(c.stdout, "%s: linked to no Anthropic organization: no organization's Claude access there\n", o.Owner)
		} else {
			fmt.Fprintf(c.stdout, "%s: its organization's Claude access comes from %s\n", o.Owner, name)
		}
		return 0
	case pos[0] == "remove":
		if !yes && !c.confirm(fmt.Sprintf("remove %s? Its agents and runs lose GitHub at once; its App's key stays in the store", pos[1])) {
			fmt.Fprintln(c.stderr, "angband: nothing changed")
			return 1
		}
		c.target(b)
		if err := a.RemoveOrganization(ctx, pos[1]); err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(c.stdout, "%s: removed. Its App's key stays in the store (an admin deletes it on the web UI, at organizations/%s), and the App on GitHub\n", pos[1], pos[1])
		return 0
	}
	c.target(b)
	o, err := c.onboard(ctx, a, pos[1], appName)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "%s: %s%s\n", o.Owner, o.State, map[bool]string{true: " (" + deref(o.Detail, "") + ")", false: ""}[o.Detail != nil])
	if o.State != gen.OrganizationStateReady {
		return 1
	}
	return 0
}

// waitAnthropic waits up to a minute for angband-authz's check of an Anthropic organization just added.
func (c *cli) waitAnthropic(ctx context.Context, a api, o gen.AnthropicOrganization) int {
	fmt.Fprintf(c.stderr, "%s: added, angband-authz is asking Anthropic…\n", o.Name)
	for deadline := time.Now().Add(time.Minute); o.State == gen.AnthropicOrganizationStateChecking && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return c.fail(ctx.Err())
		case <-time.After(2 * time.Second):
		}
		l, err := a.AnthropicOrganizations(ctx)
		if err != nil {
			return c.fail(err)
		}
		for _, x := range l {
			if x.Name == o.Name {
				o = x
			}
		}
	}
	fmt.Fprintf(c.stdout, "%s: %s%s\n", o.Name, o.State, map[bool]string{true: " (" + deref(o.Detail, "") + ")", false: ""}[o.Detail != nil])
	if o.State != gen.AnthropicOrganizationStateReady {
		return 1
	}
	fmt.Fprintf(c.stdout, "link an organization to it: angband organizations anthropic <org> %s\n", o.Name)
	return 0
}

func deref[T any](s *T, def T) T {
	if s == nil {
		return def
	}
	return *s
}

// formPage posts Angband's manifest to GitHub from the browser, as GitHub's manifest flow wants.
var formPage = template.Must(template.New("form").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Angband: onboard {{.Owner}}</title></head>
<body onload="document.forms[0].submit()">
<p>Creating Angband's GitHub App on {{.Owner}}, on GitHub…</p>
<form action="{{.FormURL}}" method="post"><input type="hidden" name="manifest" value="{{.Manifest}}">
<noscript><button type="submit">Create it on GitHub</button></noscript></form>
</body></html>`))

// onboard runs GitHub's manifest flow through a browser on this machine: a page here posts the manifest to GitHub,
// GitHub sends the browser back here with the code, then to the App's installation, then back here once installed.
// Then it waits for angband-authz's check.
func (c *cli) onboard(ctx context.Context, a api, owner, appName string) (gen.Organization, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return gen.Organization{}, err
	}
	defer ln.Close()
	base := "http://" + ln.Addr().String()
	start := gen.OrganizationStart{Owner: owner, RedirectUrl: base + "/created", SetupUrl: ptrTo(base + "/installed")}
	if appName != "" {
		start.AppName = &appName
	}
	m, err := a.StartOrganization(ctx, start)
	if err != nil {
		return gen.Organization{}, err
	}
	done := make(chan error, 1)
	finish := func(err error) {
		select {
		case done <- err:
		default:
		}
	}
	page := func(w http.ResponseWriter, msg string) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, msg)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = formPage.Execute(w, map[string]string{"Owner": owner, "FormURL": m.FormUrl, "Manifest": m.Manifest})
	})
	mux.HandleFunc("GET /created", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != m.State {
			page(w, "Not this onboarding's: start again with angband organizations add.")
			return
		}
		o, err := a.FinishOrganizationApp(r.Context(), owner, r.URL.Query().Get("code"), m.State)
		if err != nil {
			page(w, "Angband didn't keep the App: "+err.Error())
			finish(err)
			return
		}
		fmt.Fprintf(c.stdout, "%s: the App is created, its key in the store. Now install it on %s, in the browser.\n", owner, owner)
		if o.InstallUrl == nil {
			finish(errors.New("angband-api gave no address to install the App at"))
			return
		}
		http.Redirect(w, r, *o.InstallUrl, http.StatusFound)
	})
	mux.HandleFunc("GET /installed", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("installation_id")
		if _, err := a.SetOrganizationInstallation(r.Context(), owner, id); err != nil {
			page(w, "Angband didn't take the installation: "+err.Error())
			finish(err)
			return
		}
		page(w, "Installed: Angband checks it now. You may close this page; the command line says when it's ready.")
		finish(nil)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	// Shutdown, not Close: the handler that ends the wait is still writing its page to the browser, which Close would
	// cut (and Go's client then retries on a new connection, refused).
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	fmt.Fprintf(c.stdout, "Open %s/ in a browser signed in to GitHub as an owner of %s (within the hour).\n", base, owner)
	select {
	case <-ctx.Done():
		return gen.Organization{}, ctx.Err()
	case <-time.After(time.Hour):
		return gen.Organization{}, errors.New("the hour is over: start again")
	case err := <-done:
		if err != nil {
			return gen.Organization{}, err
		}
	}
	// angband-authz checks the installation within seconds.
	var last gen.Organization
	for range 30 {
		// An onboarder an admin accepted sees theirs only.
		l, err := a.Onboardings(ctx)
		if err == nil && !slices.ContainsFunc(l, func(o gen.Organization) bool { return strings.EqualFold(o.Owner, owner) }) {
			l, err = a.Organizations(ctx)
		}
		if err != nil {
			return gen.Organization{}, err
		}
		for _, o := range l {
			if strings.EqualFold(o.Owner, owner) {
				last = o
			}
		}
		if last.State == gen.OrganizationStateReady || last.State == gen.OrganizationStateRefused {
			break
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return last, nil
}

func ptrTo[T any](v T) *T { return &v }
