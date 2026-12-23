package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/apiclient"
)

// backend is how a user command reaches Angband: angband-api once logged in (plans/phase-8-api-and-web.md, decision
// 14), else the kubeconfig. Both answer in internal/agent's types, so a command prints the same either way.
type backend interface {
	Up(ctx context.Context, o agent.UpOptions, progress func(string)) error
	Exec(ctx context.Context, name string, o agent.ExecOptions) (int, error)
	Extend(ctx context.Context, name string, ttl time.Duration) (time.Time, error)
	List(ctx context.Context, name string) ([]agent.Status, error)
	Check(ctx context.Context, name string) ([]agent.Result, error)
	Decisions(ctx context.Context, name string, since time.Time, follow bool, emit func(agent.Decision)) error
	Runs(ctx context.Context, name string) ([]agent.RunStatus, error)
	Output(ctx context.Context, name string, follow bool, w io.Writer) error
	IsRun(ctx context.Context, name string) (bool, error)
	DownRun(ctx context.Context, name string) error
	Down(ctx context.Context, name string, keepWorkspace bool) error
	// Where says where a change goes, printed before it is made.
	Where() string
}

// kube is the kubeconfig's way: the user's own rights, in a namespace.
type kube struct {
	*agent.Client
	context string
}

func (k kube) Up(ctx context.Context, o agent.UpOptions, progress func(string)) error {
	k.Progress = func(f string, a ...any) { progress(fmt.Sprintf(f, a...)) }
	return k.Client.Up(ctx, o)
}

func (k kube) Decisions(ctx context.Context, name string, since time.Time, follow bool, emit func(agent.Decision)) error {
	past, err := k.Logs(ctx, name, since)
	if err != nil {
		return err
	}
	for _, x := range past.Decisions {
		emit(x)
	}
	if follow {
		return k.Follow(ctx, name, past, emit)
	}
	return nil
}

func (k kube) Where() string { return fmt.Sprintf("context %s, namespace %s", k.context, k.Namespace) }

// api is angband-api's way: the user's GitHub login, their own namespace.
type api struct {
	*apiclient.Client
	login *apiclient.Login
}

func (a api) Where() string { return fmt.Sprintf("angband-api %s, as %s", a.login.API, a.login.GitHub) }
