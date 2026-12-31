package controller

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/trigger"
	"github.com/cheleb/angband-synth/internal/userdir"
)

// The labels and annotations on a run the controller started (its Job, pod and grant).
const (
	LabelCreatedBy    = "angband.io/created-by"
	CreatedBy         = "angband-controller"
	LabelIssue        = "angband.io/issue" // the issue's number; the repository is the run's angband.io/repo
	LabelUser         = "angband.io/user"  // the user a labeller's run acts as (their id; the namespace's own label)
	AnnotationTrigger = "angband.io/trigger"
	// AnnotationTask is the SHA-256 of the text a run got (title, blank line, body): what its labeller vouched for.
	AnnotationTask     = "angband.io/task-sha256"
	AnnotationReported = "angband.io/reported" // "true" once the run's end is on the issue
)

// Run is a run the controller started, as it needs it.
type Run struct {
	Name        string
	Namespace   string // "" in the tests: the shared one
	Owner, Repo string
	Issue       int
	Trigger     string
	Started     time.Time
	Ended       bool
	Succeeded   bool
	DeadlineHit bool
	ExitCode    *int32
	Reason      string // the run's wrapper's reason, if it failed before the command
	Reported    bool
}

// Start says which run to start, and where.
type Start struct {
	Namespace           string // the labeller's (since 15d, never the shared one)
	Owner, Repo         string
	Profile             string
	Command             []string
	Deadline            time.Duration
	Labels, Annotations map[string]string
	Credentials         map[string]string // provider → choice
}

// Runs is how the controller starts and watches runs (internal/agent in the cluster, a fake in the tests).
type Runs interface {
	Start(ctx context.Context, s Start) (string, error)
	List(ctx context.Context) ([]Run, error)
	MarkReported(ctx context.Context, r Run) error
	// Credentials are those a run with this profile may have (its harness's), and the user's own choices among them (the
	// angband-user ConfigMap in their namespace): provider → choice, none if they have none.
	Credentials(ctx context.Context, namespace, profile string) (agent.Credentials, map[string]string, error)
}

// Controller is one poll after another.
type Controller struct {
	Cfg *Config
	// Repositories are what it watches, asked at each poll (KubeRepositories). With an error, those it could read.
	Repositories func(ctx context.Context) ([]Repository, error)
	// Running says on each repository which issues have a run going; nil: nowhere (some tests).
	Running Running
	Users   *userdir.Dir // the active Users: who a label's author is
	GitHub  *GitHub
	// Named, if set, says at each poll which owners' calls use their own placeholder (GitHub.Named; KubeRuns.Named).
	Named    func(ctx context.Context) (map[string]bool, error)
	Runs     Runs
	Log      *slog.Logger
	Deadline time.Duration // 0: the agents' ConfigMap's
	Now      func() time.Time
	waiting  map[string]bool // issues told they wait for a free run (once each, per process)
	watched  []string        // the repositories last logged
	going    Going           // as of this poll
}

// Poll reports the runs that ended, then starts runs for the labelled issues, within MaxRuns.
func (c *Controller) Poll(ctx context.Context) error {
	if c.waiting == nil {
		c.waiting = map[string]bool{}
	}
	if c.Named != nil {
		// Unread, the last poll's stay: a run's report needs them as much as a new label.
		if named, err := c.Named(ctx); err != nil {
			c.Log.Warn("the watched list: not read", "err", err)
		} else {
			c.GitHub.Named = named
		}
	}
	runs, err := c.Runs.List(ctx)
	if err != nil {
		return fmt.Errorf("runs: %w", err)
	}
	var errs []error
	active := 0
	busy := map[string]bool{}
	c.going = Going{}
	for _, r := range runs {
		if !r.Ended {
			active++
			busy[key(r.Owner, r.Repo, r.Issue)] = true
			c.going.add(r.Owner, r.Repo, r.Issue)
			continue
		}
		if !r.Reported {
			if err := c.report(ctx, r); err != nil {
				errs = append(errs, err)
				c.going.add(r.Owner, r.Repo, r.Issue)
			}
		}
	}
	if c.Running != nil {
		errs = append(errs, c.Running.Set(ctx, c.going))
	}
	repos, err := c.Repositories(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	if err == nil || len(repos) > 0 {
		c.logWatched(repos)
	}
	for _, rp := range repos {
		owner, repo, full := rp.Owner, rp.Repo, rp.Owner+"/"+rp.Repo
		for i := range rp.Triggers {
			t := &rp.Triggers[i]
			issues, err := c.GitHub.LabelledIssues(ctx, owner, repo, t.Label)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s, label %s: %w", full, t.Label, err))
				continue
			}
			for _, is := range issues {
				k := key(owner, repo, is.Number)
				if busy[k] {
					continue
				}
				if active >= c.Cfg.MaxRuns {
					errs = append(errs, c.tellWaiting(ctx, owner, repo, is.Number))
					continue
				}
				started, err := c.consider(ctx, t, is)
				if err != nil {
					errs = append(errs, fmt.Errorf("%s#%d: %w", full, is.Number, err))
				}
				if started {
					active++
					busy[k] = true
					delete(c.waiting, k)
				}
			}
		}
	}
	return errors.Join(errs...)
}

func key(owner, repo string, n int) string { return owner + "/" + repo + "#" + strconv.Itoa(n) }

// waitingText starts the comment that tells an issue it waits for a free run.
const waitingText = "Waiting: "

// tellWaiting tells an issue it waits, once: remembered in this process, and after a restart read from the issue's
// comments (the controller's own, by their text).
func (c *Controller) tellWaiting(ctx context.Context, owner, repo string, n int) error {
	k := key(owner, repo, n)
	if c.waiting[k] {
		return nil
	}
	comments, err := c.GitHub.Comments(ctx, owner, repo, n)
	if err != nil {
		return err
	}
	c.waiting[k] = true
	if slices.ContainsFunc(comments, func(s string) bool { return strings.HasPrefix(s, waitingText) }) {
		return nil
	}
	return c.GitHub.Comment(ctx, owner, repo, n, fmt.Sprintf(
		waitingText+"%d run(s) at once at most, all busy. This issue starts as soon as one ends.", c.Cfg.MaxRuns))
}

// consider checks a labelled issue, claims it and starts its run; it says whether a run started.
func (c *Controller) consider(ctx context.Context, t *trigger.Trigger, is trigger.Issue) (bool, error) {
	o, r, n := is.Owner, is.Repo, is.Number
	refuse := func(why string) (bool, error) {
		c.Log.Info("refused", "repo", o+"/"+r, "issue", n, "label", t.Label, "why", why)
		removed, err := c.GitHub.RemoveLabel(ctx, o, r, n, t.Label)
		if err != nil || !removed {
			return false, err // someone else took the label: their call
		}
		return false, c.GitHub.Comment(ctx, o, r, n, fmt.Sprintf("Not started: %s. The label `%s` is removed.", why, t.Label))
	}
	is.Task = is.Title + "\n\n" + is.Body
	if len(is.Task) > MaxTask {
		return refuse(fmt.Sprintf("the issue's text is %d bytes, more than %d", len(is.Task), MaxTask))
	}
	// Who put the label on, and when: the latest such event.
	events, err := c.GitHub.Events(ctx, o, r, n)
	if err != nil {
		return false, err
	}
	var labelled *Event
	var renamed time.Time
	for i, e := range events {
		switch {
		case e.Event == "labeled" && e.Label == t.Label:
			labelled = &events[i]
		case e.Event == "renamed":
			renamed = e.At
		}
	}
	if labelled == nil {
		return false, fmt.Errorf("label %s: no labeled event", t.Label)
	}
	perm, err := c.GitHub.Permission(ctx, o, r, labelled.Actor)
	if err != nil {
		return false, err
	}
	if perm != "admin" && perm != "write" {
		return refuse(fmt.Sprintf("@%s put the label on, with `%s` permission on this repository; starting a run needs `write`", labelled.Actor, perm))
	}
	// The text that was approved is the text that runs.
	edited, err := c.GitHub.LastEdited(ctx, o, r, n)
	if err != nil {
		return false, err
	}
	// GitHub's times are to the second: an edit in the label's second may be after it. Never edited is zero.
	if (!edited.IsZero() && !edited.Before(labelled.At)) || (!renamed.IsZero() && !renamed.Before(labelled.At)) {
		return refuse("the issue was edited after the label was put on; put it on again to run what it says now")
	}
	// Whose identity the run acts with (plans/phase-7g-users.md, decision 10).
	as, why, err := c.runAs(ctx, t, labelled.Actor, o)
	if err != nil {
		return false, err
	}
	if why != "" {
		return refuse(why)
	}
	// Said on the Repository first, so that it can't be removed under the run. If it just was, nothing starts. A claim that
	// fails after this is forgotten at the next poll.
	if c.Running != nil {
		if err := c.Running.Add(ctx, o, r, c.going.add(o, r, n)); err != nil {
			return false, err
		}
	}
	// The claim: the label's removal is the lock (a 404: someone else has it).
	removed, err := c.GitHub.RemoveLabel(ctx, o, r, n, t.Label)
	if err != nil || !removed {
		return false, err
	}
	if err := c.GitHub.AddLabel(ctx, o, r, n, LabelRunning); err != nil {
		return false, err
	}
	command, err := t.Render(is)
	// What runs, said: the text's hash and its last edit, so that anyone can tell afterwards what was vouched for.
	sum := sha256.Sum256([]byte(is.Task))
	task := hex.EncodeToString(sum[:])
	text := "never edited"
	last := edited
	if renamed.After(last) {
		last = renamed
	}
	if !last.IsZero() {
		text = "last edited " + last.UTC().Format(time.RFC3339)
	}
	if err == nil {
		labels := map[string]string{LabelCreatedBy: CreatedBy, LabelIssue: strconv.Itoa(n), LabelUser: as.user.ID}
		var name string
		name, err = c.Runs.Start(ctx, Start{Namespace: as.namespace, Owner: o, Repo: r, Profile: t.Profile, Command: command,
			Deadline: c.Deadline, Labels: labels, Annotations: map[string]string{AnnotationTrigger: t.Label, AnnotationTask: task},
			Credentials: as.credentials})
		if err == nil {
			c.Log.Info("run started", "run", name, "repo", o+"/"+r, "issue", n, "label", t.Label, "by", labelled.Actor,
				"runAs", t.RunAs, "user", as.user.ID, "namespace", as.namespace)
			return true, c.GitHub.Comment(ctx, o, r, n, fmt.Sprintf(
				"Started run `%s` as @%s, in their namespace (label `%s`, put on by them), on the issue's title and body as "+
					"they were then (%s; SHA-256 `%s`). @%s can follow it on Angband's web UI, or with `angband output %s -f`.",
				name, labelled.Actor, t.Label, text, task[:12], labelled.Actor, name))
		}
	}
	c.Log.Warn("run not started", "repo", o+"/"+r, "issue", n, "user", as.user.ID, "err", err)
	_, _ = c.GitHub.RemoveLabel(ctx, o, r, n, LabelRunning)
	return false, errors.Join(err, c.GitHub.AddLabel(ctx, o, r, n, LabelFailed),
		c.GitHub.Comment(ctx, o, r, n, "The run couldn't start: "+trim(hideID(err.Error(), as.user.ID), 300)))
}

// target is where a run goes and what it acts as: its labeller's namespace, identity and credentials.
type target struct {
	namespace   string
	user        userdir.User
	credentials map[string]string
}

// runAs is a trigger's policy applied to the label's author: the run's target, or why it is refused (a comment on the
// issue). An error is the cluster's (tried again at the next poll). Since step 15d every run is its labeller's, in their
// namespace: runAs only says which access it uses. labeller and labeller-or-federated (the same since 15d): the
// labeller's own choices, else the cluster's defaults (their subscription); federated: the organization's access, which
// an admin must have granted the labeller on the repository's organization, for runs.
func (c *Controller) runAs(ctx context.Context, t *trigger.Trigger, actor, owner string) (target, string, error) {
	u, ok := c.Users.ByHandle(actor)
	if !ok {
		return target{}, fmt.Sprintf("the label `%s` runs as the person who put it on, and @%s is not one of this cluster's users", t.Label, actor), nil
	}
	// The organizations they work in are an admin's to grant (plans/granted-organizations.md), as for their agents.
	if !slices.Contains(u.Organizations, strings.ToLower(owner)) {
		return target{}, fmt.Sprintf("no Angband admin granted @%s the organization %s: one grants it (angband users organizations %s %s grant)",
			actor, owner, u.GitHub, owner), nil
	}
	ns := agent.UserNamespace(u.ID)
	credentials, prefs, err := c.Runs.Credentials(ctx, ns, t.Profile)
	if r, ok := agent.RefusalOf(err); ok && r.Kind != agent.Unavailable {
		// The profile is gone, or its harness is, or its image isn't one agents may run: an admin's to fix, not retried. An
		// image still being inspected is.
		return target{}, fmt.Sprintf("the label `%s` can't start a run: %s", t.Label, r.Msg), nil
	}
	if pe := (*PreferenceError)(nil); errors.As(err, &pe) {
		// A preference that isn't one of the cluster's choices is the user's to fix: refused, not retried.
		return target{}, fmt.Sprintf("@%s's preferences can't be used: %s", actor, hideID(pe.Error(), u.ID)), nil
	}
	if err != nil {
		return target{}, "", err
	}
	granted := u.Federated[strings.ToLower(owner)].Runs
	grantIt := fmt.Sprintf("an admin grants it (angband users federated %s %s runs)", u.GitHub, owner)
	// Every provider of the profile's harness resolved, as the run will have it: the trigger's, else the user's choice, else the cluster's default.
	creds := map[string]string{}
	for _, prov := range slices.Sorted(maps.Keys(credentials)) {
		pr := credentials[prov]
		choice := cmp.Or(prefs[prov], pr.Default)
		if t.RunAs == v1alpha1.RunAsFederated {
			if org := pick(pr, func(cr agent.Credential) bool { return cr.ByGrant }); org != "" {
				if !granted {
					return target{}, fmt.Sprintf("the label `%s` runs on the organization's access (%s=%s), which no admin granted "+
						"@%s on %s for runs: %s", t.Label, prov, org, actor, owner, grantIt), nil
				}
				creds[prov] = org
				continue
			}
		}
		// The organization's access only with an admin's grant on the repository's organization, for runs (step
		// 15b); else the labeller's own subscription. A refusal on a subscription says what to do instead: an admin
		// allows subscriptions, or the labeller prefers the organization's access (once granted it).
		org := pick(pr, func(cr agent.Credential) bool { return cr.ByGrant })
		prefer := fmt.Sprintf("@%s prefers the organization's access (%s=%s: Settings, on Angband's web UI)", actor, prov, org)
		ask := ""
		switch {
		case org == "":
		case pr.Choices[choice].ByGrant && !granted: // preferred, not granted: the grant is what's missing
			ask = fmt.Sprintf(", or an admin grants @%s the organization's access on %s for runs (angband users federated %s %s runs)",
				actor, owner, u.GitHub, owner)
		case granted:
			ask = fmt.Sprintf(", or %s, which an admin granted them on %s for runs", prefer, owner)
		default:
			ask = fmt.Sprintf(", or an admin grants @%s the organization's access on %s for runs (angband users federated %s %s runs) "+
				"and %s", actor, owner, u.GitHub, owner, prefer)
		}
		if pr.Choices[choice].ByGrant && !granted {
			personal := pick(pr, func(cr agent.Credential) bool { return cr.Secret == SubscriptionSecret })
			if personal == "" && !pr.Choices[pr.Default].ByGrant {
				personal = pr.Default // another provider's: a person's own key, such as Gemini's
			}
			if personal == "" {
				return target{}, fmt.Sprintf("@%s's credential is %s=%s, the organization's access, which no admin granted them "+
					"on %s for runs, and this cluster has no subscription to use instead: %s", actor, prov, choice, owner, grantIt), nil
			}
			choice = personal
		}
		creds[prov] = choice
		if pr.Choices[choice].Secret == SubscriptionSecret && !c.Cfg.AllowPersonal {
			return target{}, fmt.Sprintf("@%s's credential is %s=%s, a personal subscription, and this cluster doesn't let a "+
				"triggered run use one: an admin allows it (controller.allowPersonal)%s", actor, prov, choice, ask), nil
		}
	}
	return target{namespace: ns, user: u, credentials: creds}, "", nil
}

// pick is a provider's first choice, by name, that is so ("": none).
func pick(pr agent.Provider, so func(agent.Credential) bool) string {
	for _, n := range slices.Sorted(maps.Keys(pr.Choices)) {
		if so(pr.Choices[n]) {
			return n
		}
	}
	return ""
}

// PreferenceError is a user's preference the controller can't use (not one of the cluster's choices): the user's to
// fix, so the run is refused rather than tried again.
type PreferenceError struct{ Err error }

func (e *PreferenceError) Error() string { return e.Err.Error() }
func (e *PreferenceError) Unwrap() error { return e.Err }

// hideID keeps a user's id out of an issue's comment (a public repository's, maybe): their handle names them there.
func hideID(s, id string) string {
	if id == "" {
		return s
	}
	return strings.ReplaceAll(s, id, "<id>")
}

// report puts a run's end on its issue: a comment (the outcome, its PRs; never its output) and the label.
func (c *Controller) report(ctx context.Context, r Run) error {
	label, outcome := LabelDone, "succeeded"
	switch {
	case r.DeadlineHit:
		label, outcome = LabelFailed, "was stopped at its deadline"
	case !r.Succeeded:
		label, outcome = LabelFailed, "failed"
		if r.ExitCode != nil {
			outcome += fmt.Sprintf(" (exit code %d)", *r.ExitCode)
		}
		if r.Reason != "" {
			outcome += ": " + trim(r.Reason, 300)
		}
	}
	body := fmt.Sprintf("Run `%s` %s.", r.Name, outcome)
	if prs, err := c.GitHub.BotPullsSince(ctx, r.Owner, r.Repo, r.Started); err == nil && len(prs) > 0 {
		slices.Sort(prs)
		body += "\n\nPull requests opened since it started: " + strings.Join(prs, ", ")
	}
	if err := c.GitHub.Comment(ctx, r.Owner, r.Repo, r.Issue, body); err != nil {
		return err
	}
	if _, err := c.GitHub.RemoveLabel(ctx, r.Owner, r.Repo, r.Issue, LabelRunning); err != nil {
		return err
	}
	if err := c.GitHub.AddLabel(ctx, r.Owner, r.Repo, r.Issue, label); err != nil {
		return err
	}
	c.Log.Info("run reported", "run", r.Name, "repo", r.Owner+"/"+r.Repo, "issue", r.Issue, "outcome", label)
	return c.Runs.MarkReported(ctx, r)
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
