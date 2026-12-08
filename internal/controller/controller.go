package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The labels and annotations on a run the controller started (its Job, pod and grant).
const (
	LabelCreatedBy     = "angband.io/created-by"
	CreatedBy          = "angband-controller"
	LabelIssue         = "angband.io/issue" // the issue's number; the repository is the run's angband.io/repo
	AnnotationTrigger  = "angband.io/trigger"
	AnnotationReported = "angband.io/reported" // "true" once the run's end is on the issue
)

// Run is a run the controller started, as it needs it.
type Run struct {
	Name        string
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

// Runs is how the controller starts and watches runs (internal/agent in the cluster, a fake in the tests).
type Runs interface {
	Start(ctx context.Context, owner, repo, profile string, command []string, deadline time.Duration, labels, annotations map[string]string) (string, error)
	List(ctx context.Context) ([]Run, error)
	MarkReported(ctx context.Context, name string) error
}

// Controller is one poll after another.
type Controller struct {
	Cfg      *Config
	GitHub   *GitHub
	Runs     Runs
	Log      *slog.Logger
	Deadline time.Duration // 0: the agents' ConfigMap's
	Now      func() time.Time
	waiting  map[string]bool // issues told they wait for a free run (once each, per process)
}

// Poll reports the runs that ended, then starts runs for the labelled issues, within MaxRuns.
func (c *Controller) Poll(ctx context.Context) error {
	if c.waiting == nil {
		c.waiting = map[string]bool{}
	}
	runs, err := c.Runs.List(ctx)
	if err != nil {
		return fmt.Errorf("runs: %w", err)
	}
	var errs []error
	active := 0
	busy := map[string]bool{}
	for _, r := range runs {
		if !r.Ended {
			active++
			busy[key(r.Owner, r.Repo, r.Issue)] = true
			continue
		}
		if !r.Reported {
			errs = append(errs, c.report(ctx, r))
		}
	}
	for _, full := range c.Cfg.Repositories {
		owner, repo, _ := strings.Cut(full, "/")
		for i := range c.Cfg.Triggers {
			t := &c.Cfg.Triggers[i]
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
func (c *Controller) consider(ctx context.Context, t *Trigger, is Issue) (bool, error) {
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
	// The claim: the label's removal is the lock (a 404: someone else has it).
	removed, err := c.GitHub.RemoveLabel(ctx, o, r, n, t.Label)
	if err != nil || !removed {
		return false, err
	}
	if err := c.GitHub.AddLabel(ctx, o, r, n, LabelRunning); err != nil {
		return false, err
	}
	command, err := t.Render(is)
	if err == nil {
		var name string
		name, err = c.Runs.Start(ctx, o, r, t.Profile, command, c.Deadline,
			map[string]string{LabelCreatedBy: CreatedBy, LabelIssue: strconv.Itoa(n)},
			map[string]string{AnnotationTrigger: t.Label})
		if err == nil {
			c.Log.Info("run started", "run", name, "repo", o+"/"+r, "issue", n, "label", t.Label, "by", labelled.Actor)
			return true, c.GitHub.Comment(ctx, o, r, n, fmt.Sprintf(
				"Started run `%s` (label `%s`, put on by @%s). People with access to the cluster: `angband output %s -f`.",
				name, t.Label, labelled.Actor, name))
		}
	}
	c.Log.Warn("run not started", "repo", o+"/"+r, "issue", n, "err", err)
	_, _ = c.GitHub.RemoveLabel(ctx, o, r, n, LabelRunning)
	return false, errors.Join(err, c.GitHub.AddLabel(ctx, o, r, n, LabelFailed),
		c.GitHub.Comment(ctx, o, r, n, "The run couldn't start: "+trim(err.Error(), 300)))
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
	return c.Runs.MarkReported(ctx, r.Name)
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
