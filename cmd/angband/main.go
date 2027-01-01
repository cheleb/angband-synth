// Command angband runs long-lived agents, one per repository (plans/phase-6-cli.md).
//
//	angband login [--api URL] [--ca FILE] [--address HOST:PORT]
//	angband signup [--api URL] [--ca FILE] [--address HOST:PORT]
//	angband logout
//	angband up <owner/repo> [--name N] [--profile P] [--ttl 8h]
//	angband open <agent>
//	angband exec <agent> [-T] -- <command…>
//	angband extend <agent> [--ttl 8h]
//	angband status [<agent>]
//	angband check <agent>
//	angband logs <agent> [--since 10m] [-f] [--json]
//	angband down <agent> [--keep-workspace] [--yes]
//	angband users | users add <handle> | users approve|suspend|reject <handle|id> [--yes]
//	angband users organizations <handle|id> <organization> grant|revoke
//	angband users federated <handle|id> <organization> agents|runs|both|none
//	angband secrets | secrets set|delete <name>
//	angband repositories | repositories declare|remove <owner/repo> [--yes]
//	angband repositories trigger <owner/repo> <label> [--profile P] [--run-as labeller] -- <command…> | untrigger <owner/repo> <label>
//	angband cache stats | ls [<host>/<prefix>] [--limit 100] | rm <host>/<prefix> [--yes] | rm --all [--yes]
//
// Once logged in (angband login), a user command goes through angband-api, as the user GitHub says they are, in
// their own namespace (plans/phase-8-api-and-web.md, decision 14). Otherwise, or with --kubeconfig, --context or -n
// (break-glass), and always for angband cache, it talks to the cluster as kubectl does: --kubeconfig, else
// $KUBECONFIG, else ~/.kube/config; the current context or --context; the namespace -n, else the context's, else
// angband-agents. Commands that change something say first where the change goes. It needs the Roles angband-agent-operator (agents' namespace) and angband-agent-logs
// (egress namespace), bound by the cluster admin; angband cache needs angband-cache-admin (egress namespace). It never
// reads a Secret: agents hold placeholders only.
package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/cheleb/angband-synth/internal/api/gen"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/cacheadmin"
)

// DefaultNamespace is the chart's agents' namespace (namespaces.agents).
const DefaultNamespace = "angband-agents"

const usage = `usage: angband [global flags] <command> [flags] [args]

  login               log in to angband-api with GitHub; user commands then go through it  --api --ca --address
  signup              ask to join, with GitHub: an admin then approves you   --api --ca --address
  logout              forget the login
  up <owner/repo>     start an agent for the repository (or resume a start)   --name --profile --ttl
                      --anthropic federated|personal (or --credential provider=choice, repeatable)
  open <agent>        start its harness (claude, or the one its profile names) in a terminal
  exec <agent> -- …   run a command in the agent, in its clone               -T (no terminal)
  extend <agent>      push the agent's grant expiry to now + ttl             --ttl
  status [<agent>]    the agents in the namespace, or one
  check <agent>       check the agent's image against the agent image contract
  logs <agent>        angband-authz's decisions for the agent               --since -f --json
  down <agent|run>    delete the agent, its grant and its workspace; or stop a run --keep-workspace --yes
  runs [<run>]        your runs (started by angband-controller), or one      --organization (an admin's)
  output <run>        the run's output                                       -f --organization
  users               the users, those waiting for approval first (an admin's)
  users add <handle>  make a GitHub account a user, who hasn't asked to join
  users approve <who> let a user in: their GitHub handle or id; also reject (a pending one), suspend --yes
  users organizations <who> <org> grant|revoke
  users federated <who> <org> agents|runs|both|none
                      grant a user the organization's access (to Claude, and to Gemini where it's linked) in a GitHub organization, or take it back
  organizations       the GitHub organizations Angband works in (an admin's)
  organizations add <org>  onboard one: GitHub creates Angband's App there, from a browser here  --app-name
                      also remove <org> --yes (one onboarded here)
  organizations accept <org> <handle>  let a user who owns it on GitHub onboard it, within the hour
  organizations anthropic [<org> <name>|none]  the Anthropic organizations, or link one's Claude access to one
  organizations anthropic add <name>  add one, its federation rule trusting this cluster  --organization-id
                      --federation-rule (also --workspace --service-account); also remove <name> --yes (one added here)
  organizations google [<org> <name>|none]  the Google Cloud projects, or link one's Gemini access to one: it says who
                      may use it at once, and asks  --yes
  organizations google add <name>  add one, its workload identity pool trusting this cluster  --project-id
                      --project-number --pool --provider; also remove <name> --yes (one added here)
  images              the images agents may run: their harnesses, and the profiles that name each
  images add <image>  add one (an admin's): Angband inspects it for its harnesses; also inspect <image> (again), and
                      remove <image> --yes (one added here, that no profile names)
  secrets             your personal secrets (such as your Claude subscription) and when you stored them
  secrets set <name>  store yours, from a prompt or a pipe; also delete <name>
  repositories        the declared repositories: their labelled issues start runs
  repositories declare <owner/repo>  declare one you're an admin of, on GitHub; also remove <owner/repo> --yes
  repositories trigger <owner/repo> <label> -- …  what a label starts ({{.Task}}: the issue)  --profile --run-as
                      also untrigger <owner/repo> <label>
  cache stats         angband-cache: size, entries, hosts, hits and misses  --egress-namespace
  cache ls [prefix]   what angband-cache holds under <host>/<path>          --limit
  cache rm <prefix>   wipe it: the next request downloads again             --all --yes

global flags, before or after the command: --api URL (angband-api's way, with the login saved for that URL);
--kubeconfig, --context, -n/--namespace (as kubectl: the kubeconfig's way, an admin's, even when logged in; cache
always goes that way)
`

const orgFlag = "the organization's runs (a trigger's runAs: federated), which Angband's admins may read"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// global are the flags every command takes: kubectl's, and angband-api's URL.
type global struct{ kubeconfig, context, namespace, api string }

func (g *global) add(fs *flag.FlagSet) {
	fs.StringVar(&g.kubeconfig, "kubeconfig", "", "the kubeconfig file (default $KUBECONFIG, else ~/.kube/config)")
	fs.StringVar(&g.context, "context", "", "the kubeconfig context (default: the current one)")
	fs.StringVar(&g.namespace, "namespace", "", "the agents' namespace (default: the context's, else "+DefaultNamespace+")")
	fs.StringVar(&g.namespace, "n", "", "short for --namespace")
	fs.StringVar(&g.api, "api", "", "angband-api's URL, https://host (default: the saved login's)")
}

// kubeconfigAsked says whether a kubectl flag asks for the kubeconfig's way.
func (g *global) kubeconfigAsked() bool {
	return g.kubeconfig != "" || g.context != "" || g.namespace != ""
}

// parse parses flags anywhere among the arguments (angband up o/r --ttl 2h) and returns the others. The caller
// has already cut the command line at "--" (exec): what follows isn't angband's.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}

type cli struct {
	g      global
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	ctx    string // the context's name, for messages
}

// command finds the command among the arguments: kubectl-style global flags may come before it
// (angband -n team-a up o/r). It returns the command and the other arguments, the global flags put back after it.
func command(args []string) (string, []string) {
	var lead []string
	for len(args) > 0 {
		a := args[0]
		name, _, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" || !slices.Contains([]string{"kubeconfig", "context", "namespace", "n", "api"}, name) {
			break
		}
		if hasValue || len(args) == 1 {
			lead, args = append(lead, a), args[1:]
		} else {
			lead, args = append(lead, a, args[1]), args[2:]
		}
	}
	if len(args) == 0 {
		return "", lead
	}
	return args[0], append(lead, args[1:]...)
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd, args := command(args)
	if cmd == "" || cmd == "-h" || cmd == "--help" || cmd == "help" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	c := &cli{stdin: stdin, stdout: stdout, stderr: stderr}
	fs := flag.NewFlagSet("angband "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	c.g.add(fs)
	// The command line after "--" (exec, a trigger's) isn't angband's.
	var tail []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, tail = args[:i], args[i+1:]
	}
	var (
		name, profile, since  string
		ttl                   = fs.Duration("ttl", 8*time.Hour, "up, extend: how long the agent's grant lasts from now")
		creds                 stringList
		anthropic             string
		keep, yes, follow, js bool
		noTTY, all            bool
		limit                 int
		egressNS              string
		caFile, address       string
		runAs                 string
		organization          bool
		anthNew               gen.AnthropicOrganizationNew
		projectNew            gen.GoogleCloudProjectNew
	)
	switch cmd {
	case "login", "signup":
		fs.StringVar(&caFile, "ca", "", "a PEM file of the CA that signs the API's certificate, when it isn't a public one")
		fs.StringVar(&address, "address", "", "host:port to connect to in place of the API's host (a port-forward, a name not in DNS yet)")
	case "up":
		fs.StringVar(&name, "name", "", "the agent's name (default: the repository's, lower-cased)")
		fs.StringVar(&profile, "profile", agent.DefaultProfile, "what the agent's grant holds (the cluster's angband-agents profiles)")
		fs.Var(&creds, "credential", "a credential chosen apart from the profile, as provider=choice (repeatable)")
		fs.StringVar(&anthropic, "anthropic", "", "the Anthropic credential: federated (the organization's) or personal (your subscription); default: the cluster's")
	case "down":
		fs.BoolVar(&keep, "keep-workspace", false, "keep the workspace volume (the clone and HOME)")
		fs.BoolVar(&yes, "yes", false, "don't ask for confirmation")
	case "users":
		fs.BoolVar(&yes, "yes", false, "suspend: don't ask for confirmation")
	case "organizations":
		fs.BoolVar(&yes, "yes", false, "remove, google: don't ask for confirmation")
		fs.StringVar(&name, "app-name", "", "add: the App's name on GitHub (default angband-<org>)")
		fs.StringVar(&anthNew.OrganizationId, "organization-id", "", "anthropic add: the organization's ID, in its Anthropic Console")
		fs.StringVar(&anthNew.FederationRuleId, "federation-rule", "", "anthropic add: its federation rule's ID (fdrl_…), the one that trusts this cluster")
		fs.Func("workspace", "anthropic add: a workspace's ID (wrkspc_…), optional", func(v string) error { anthNew.WorkspaceId = &v; return nil })
		fs.Func("service-account", "anthropic add: a service account's ID (svac_…), optional", func(v string) error { anthNew.ServiceAccountId = &v; return nil })
		fs.StringVar(&projectNew.ProjectId, "project-id", "", "google add: the project's ID")
		fs.StringVar(&projectNew.ProjectNumber, "project-number", "", "google add: the project's number")
		fs.StringVar(&projectNew.Pool, "pool", "", "google add: its workload identity pool's ID")
		fs.StringVar(&projectNew.Provider, "provider", "", "google add: the pool's provider's ID, the one that trusts this cluster")
	case "images":
		fs.BoolVar(&yes, "yes", false, "remove: don't ask for confirmation")
	case "repositories":
		fs.BoolVar(&yes, "yes", false, "remove: don't ask for confirmation")
		fs.StringVar(&profile, "profile", "", "trigger: what its runs' grants hold")
		fs.StringVar(&runAs, "run-as", "", "trigger: labeller (the default), or an admin's federated or labeller-or-federated")
	case "runs":
		fs.BoolVar(&organization, "organization", false, orgFlag)
	case "output":
		fs.BoolVar(&follow, "f", false, "follow: until the run ends")
		fs.BoolVar(&organization, "organization", false, orgFlag)
	case "logs":
		fs.StringVar(&since, "since", "10m", "how far back")
		fs.BoolVar(&follow, "f", false, "follow: print new decisions as they come")
		fs.BoolVar(&js, "json", false, "angband-authz's records as JSON, one a line")
	case "exec":
		fs.BoolVar(&noTTY, "T", false, "no terminal, even if stdin is one")
	case "cache":
		fs.StringVar(&egressNS, "egress-namespace", "", "where angband-cache runs (default: from the cluster's angband-agents ConfigMap)")
		fs.IntVar(&limit, "limit", 100, "ls: at most this many entries (0: all)")
		fs.BoolVar(&yes, "yes", false, "rm: don't ask for confirmation")
		fs.BoolVar(&all, "all", false, "rm: everything angband-cache holds")
	}
	pos, err := parse(fs, args)
	if err != nil {
		return 2
	}
	want := map[string][2]int{"up": {1, 1}, "open": {1, 1}, "exec": {1, 1}, "extend": {1, 1}, "status": {0, 1}, "check": {1, 1}, "logs": {1, 1}, "down": {1, 1}, "cache": {1, 2},
		"runs": {0, 1}, "output": {1, 1}, "login": {0, 0}, "signup": {0, 0}, "users": {0, 4}, "secrets": {0, 2}, "repositories": {0, 3}, "organizations": {0, 3}, "images": {0, 2}, "logout": {0, 0}}
	n, ok := want[cmd]
	if !ok {
		fmt.Fprintf(stderr, "angband: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if len(pos) < n[0] || len(pos) > n[1] || (cmd == "exec") != (len(tail) > 0) && cmd != "repositories" || (cmd == "cache" && !cacheArgs(pos, all)) || (cmd == "users" && !usersArgs(pos)) ||
		(cmd == "secrets" && !secretsArgs(pos)) || (cmd == "organizations" && !organizationsArgs(pos)) || (cmd == "images" && !imagesArgs(pos)) || (cmd == "repositories" && !repositoriesArgs(pos, tail)) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch cmd {
	case "login", "signup":
		return c.login(ctx, cmd == "signup", caFile, address)
	case "logout":
		return c.logout()
	}
	if cmd == "cache" {
		ac, err := c.client()
		if err != nil {
			return c.fail(err)
		}
		return c.cache(ctx, ac, pos, egressNS, limit, yes, all)
	}
	b, err := c.backend()
	if err != nil {
		return c.fail(err)
	}
	if organization {
		a, ok := b.(api)
		if !ok {
			return c.fail(errors.New("--organization goes through angband-api (angband login); with a kubeconfig, they're the runs of the agents' namespace: -n " + DefaultNamespace))
		}
		a.Organization = true
	}

	switch cmd {
	case "up":
		owner, repo, err := agent.ParseRepo(pos[0])
		if err == nil && name != "" {
			err = agent.CheckName(name)
		}
		if err != nil {
			return c.fail(err)
		}
		if anthropic != "" {
			creds = append(creds, "anthropic="+anthropic)
		}
		chosen, err := agent.ParseCredentialFlags(creds)
		if err != nil {
			return c.fail(err)
		}
		c.target(b)
		return c.fail(b.Up(ctx, agent.UpOptions{Owner: owner, Repo: repo, Name: name, Profile: profile, TTL: *ttl, Credentials: chosen},
			func(line string) { fmt.Fprintln(stdout, line) }))
	case "users":
		return c.users(ctx, b, pos, yes)
	case "secrets":
		return c.secrets(ctx, b, pos)
	case "organizations":
		return c.organizations(ctx, b, pos, name, anthNew, projectNew, yes)
	case "images":
		return c.images(ctx, b, pos, yes)
	case "repositories":
		return c.repositories(ctx, b, pos, tail, profile, runAs, yes)
	case "exec":
		return c.exec(ctx, b, pos[0], agent.ExecOptions{Command: tail}, noTTY)
	case "open":
		return c.exec(ctx, b, pos[0], agent.ExecOptions{Harness: true}, false)
	case "extend":
		c.target(b)
		at, err := b.Extend(ctx, pos[0], *ttl)
		if err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(stdout, "agent %s: grant expires %s\n", pos[0], at.Local().Format(time.RFC1123))
		return 0
	case "status":
		var one string
		if len(pos) == 1 {
			one = pos[0]
		}
		l, err := b.List(ctx, one)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "AGENT\tREPOSITORY\tHARNESS\tPOD\tGRANT\tEXPIRES\tWORKSPACE")
		for _, s := range l {
			exp := "-"
			if !s.ExpiresAt.IsZero() {
				exp = time.Until(s.ExpiresAt).Round(time.Minute).String()
				if time.Now().After(s.ExpiresAt) {
					exp = "expired"
				}
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, s.Repo, cmp.Or(s.Harness, "-"), s.Pod, s.Grant, exp, s.Workspace)
		}
		_ = w.Flush()
		return 0
	case "check":
		rs, err := b.Check(ctx, pos[0])
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "RULE\tRESULT\tDETAIL")
		failed := 0
		for _, r := range rs {
			res := "pass"
			if !r.OK {
				res, failed = "FAIL", failed+1
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", r.Rule, res, r.Detail)
		}
		_ = w.Flush()
		if failed > 0 {
			fmt.Fprintf(stderr, "angband: agent %s: %d of %d rules fail (docs/guide/10-agent-images.md)\n", pos[0], failed, len(rs))
			return 1
		}
		fmt.Fprintf(stdout, "agent %s: its image follows the agent image contract\n", pos[0])
		return 0
	case "logs":
		d, err := time.ParseDuration(since)
		if err != nil {
			return c.fail(fmt.Errorf("--since %q: %w", since, err))
		}
		emit := func(x agent.Decision) {
			if js {
				b, _ := json.Marshal(x.Record)
				fmt.Fprintln(stdout, string(b))
			} else {
				fmt.Fprintln(stdout, x.Line())
			}
		}
		return c.fail(b.Decisions(ctx, pos[0], time.Now().Add(-d), follow, emit))
	case "runs":
		var one string
		if len(pos) == 1 {
			one = pos[0]
		}
		l, err := b.Runs(ctx, one)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "RUN\tREPOSITORY\tHARNESS\tSTATE\tSTARTED\tDURATION\tEXIT")
		for _, r := range l {
			started, exit := "-", "-"
			if !r.Started.IsZero() {
				started = r.Started.Local().Format(time.DateTime)
			}
			if r.ExitCode != nil {
				exit = fmt.Sprint(*r.ExitCode)
				if r.Reason != "" {
					exit += " (" + r.Reason + ")"
				}
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, r.Repo, cmp.Or(r.Harness, "-"), r.State, started, r.Duration, exit)
		}
		_ = w.Flush()
		return 0
	case "output":
		return c.fail(b.Output(ctx, pos[0], follow, stdout))
	case "down":
		c.target(b)
		// Asked before anything reaches the cluster: an agent or a run goes the same way, with its grant.
		q := fmt.Sprintf("delete %s: an agent with its grant%s, or a run with its pod and grant?", pos[0], map[bool]string{false: " and workspace", true: ""}[keep])
		if !yes && !c.confirm(q) {
			fmt.Fprintln(stderr, "angband: nothing deleted")
			return 1
		}
		isRun, err := b.IsRun(ctx, pos[0])
		if err != nil {
			return c.fail(err)
		}
		if isRun {
			if keep {
				return c.fail(fmt.Errorf("run %s: --keep-workspace is for agents (a run's workspace goes with its pod): nothing deleted", pos[0]))
			}
			if err := b.DownRun(ctx, pos[0]); err != nil {
				return c.fail(err)
			}
			fmt.Fprintf(stdout, "run %s down\n", pos[0])
			return 0
		}
		if err := b.Down(ctx, pos[0], keep); err != nil {
			return c.fail(err)
		}
		fmt.Fprintf(stdout, "agent %s down\n", pos[0])
		return 0
	}
	return 2
}

// client builds the agents' client from the kubeconfig, as kubectl does.
func (c *cli) client() (*agent.Client, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = c.g.kubeconfig
	over := &clientcmd.ConfigOverrides{CurrentContext: c.g.context}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, over)
	raw, err := cc.RawConfig()
	if err != nil {
		return nil, err
	}
	c.ctx = raw.CurrentContext
	if c.g.context != "" {
		c.ctx = c.g.context
	}
	if c.ctx == "" {
		return nil, errors.New("no kubeconfig context (none current, no --context)")
	}
	ns := c.g.namespace
	if ns == "" {
		ns = contextNamespace(raw, c.ctx)
	}
	cfg, err := cc.ClientConfig()
	if err != nil {
		return nil, err
	}
	kc, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &agent.Client{KC: kc, Dyn: dyn, REST: cfg, Namespace: ns}, nil
}

func contextNamespace(raw clientcmdapi.Config, name string) string {
	if x, ok := raw.Contexts[name]; ok && x.Namespace != "" {
		return x.Namespace
	}
	return DefaultNamespace
}

// target says where a change goes, before making it: switching contexts for something else is easy to forget.
func (c *cli) target(b backend) {
	fmt.Fprintln(c.stderr, b.Where())
}

// confirm asks on stderr and reads one answer; anything but y or yes (or no answer) is no.
func (c *cli) confirm(q string) bool {
	fmt.Fprintf(c.stderr, "%s [y/N] ", q)
	line, _ := bufio.NewReader(c.stdin).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

func (c *cli) fail(err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintln(c.stderr, "angband:", err)
	return 1
}

// exec runs the command, or the agent's harness, in the agent; a terminal when stdin and stdout are one (claude interactive), unless -T.
// Without a terminal, stdin goes to the command only when it isn't a terminal itself (piped or redirected): a terminal
// never ends its input, so a command reading it (claude -p waits for piped input) would wait for nothing.
func (c *cli) exec(ctx context.Context, ac backend, name string, o agent.ExecOptions, noTTY bool) int {
	o.Stdin, o.Stdout, o.Stderr = c.stdin, c.stdout, c.stderr
	in, isFile := c.stdin.(*os.File)
	out, outFile := c.stdout.(*os.File)
	if !noTTY && isFile && outFile && term.IsTerminal(int(in.Fd())) && term.IsTerminal(int(out.Fd())) {
		state, err := term.MakeRaw(int(in.Fd()))
		if err != nil {
			return c.fail(err)
		}
		defer func() { _ = term.Restore(int(in.Fd()), state) }()
		o.TTY = true
		o.Size = newSizeQueue(ctx, int(out.Fd()))
	}
	if !o.TTY && !sendsInput(c.stdin) {
		o.Stdin = nil
	}
	code, err := ac.Exec(ctx, name, o)
	if err != nil {
		return c.fail(err)
	}
	return code
}

// sendsInput says whether stdin has input to pass on: anything but a terminal (a pipe, a file, a reader in tests).
func sendsInput(r io.Reader) bool {
	f, ok := r.(*os.File)
	return r != nil && (!ok || !term.IsTerminal(int(f.Fd())))
}

// cache runs angband cache stats | ls | rm (plans/phase-7f-artifact-cache.md, decision 10). Only angband-cache: hosts
// on an external repository manager are the manager's to browse and wipe, and the commands say so.
func (c *cli) cache(ctx context.Context, ac *agent.Client, pos []string, egressNS string, limit int, yes, all bool) int {
	sub, arg := pos[0], ""
	if len(pos) == 2 {
		arg = pos[1]
	}
	if egressNS == "" {
		cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
		if err != nil {
			return c.fail(fmt.Errorf("%w (or say where angband-cache runs: --egress-namespace)", err))
		}
		egressNS = cfg.Gateway.Namespace
	}
	cc := &cacheadmin.Client{KC: ac.KC, Namespace: egressNS}
	st, err := cc.Stats(ctx)
	if err != nil {
		return c.fail(err)
	}
	if err := cacheadmin.CheckPrefix(arg, st.Hosts); err != nil {
		return c.fail(err)
	}
	switch sub {
	case "stats":
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintf(w, "hosts\t%s\n", strings.Join(st.Hosts, ", "))
		fmt.Fprintf(w, "size\t%s of %s (%d entries)\n", human(st.Bytes), human(st.MaxBytes), st.Entries)
		fmt.Fprintf(w, "since\t%s\n", st.Since.Local().Format(time.RFC1123))
		results := make([]string, 0, len(st.Requests))
		for r := range st.Requests {
			results = append(results, r)
		}
		slices.Sort(results)
		for _, r := range results {
			fmt.Fprintf(w, "  %s\t%d\n", r, st.Requests[r])
		}
		fmt.Fprintf(w, "downloaded\t%s\n", human(st.UpstreamBytes))
		fmt.Fprintf(w, "evicted\t%d\n", st.Evictions)
		_ = w.Flush()
		return 0
	case "ls":
		l, err := cc.List(ctx, arg, limit)
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "KEY\tSTATUS\tSIZE\tCACHED\tLAST USED\tEXPIRES")
		for _, e := range l.Entries {
			exp := "never"
			if !e.Expires.IsZero() {
				exp = e.Expires.Local().Format("2006-01-02 15:04")
			}
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\n", e.Key, e.Status, human(e.Size),
				e.CachedAt.Local().Format("2006-01-02 15:04"), e.LastUsed.Local().Format("2006-01-02 15:04"), exp)
		}
		_ = w.Flush()
		if l.Truncated {
			fmt.Fprintf(c.stderr, "angband: only the first %d entries: --limit 0 for all, or a longer prefix\n", limit)
		}
		return 0
	}
	// rm: say what goes before it goes.
	l, err := cc.List(ctx, arg, 0)
	if err != nil {
		return c.fail(err)
	}
	var size int64
	for _, e := range l.Entries {
		size += e.Size
	}
	what := "under " + arg
	if all {
		what = "in all"
	}
	if len(l.Entries) == 0 {
		fmt.Fprintf(c.stdout, "angband-cache holds nothing %s\n", what)
		return 0
	}
	fmt.Fprintf(c.stderr, "context %s, namespace %s\n", c.ctx, egressNS)
	if !yes && !c.confirm(fmt.Sprintf("remove %d entries (%s) %s from angband-cache? The next requests download them again.", len(l.Entries), human(size), what)) {
		fmt.Fprintln(c.stderr, "angband: nothing removed")
		return 1
	}
	d, err := cc.Delete(ctx, arg, all)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "removed %d entries (%s)\n", d.Removed, human(d.Bytes))
	return 0
}

// cacheArgs says whether angband cache's arguments make sense (checked with the usage, before any kubeconfig).
func cacheArgs(pos []string, all bool) bool {
	arg := ""
	if len(pos) == 2 {
		arg = pos[1]
	}
	switch pos[0] {
	case "stats":
		return arg == "" && !all
	case "ls":
		return !all
	case "rm":
		return (arg != "") != all
	}
	return false
}

// human writes a size in bytes with a binary unit (as Kubernetes quantities: Ki, Mi, Gi).
func human(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }
