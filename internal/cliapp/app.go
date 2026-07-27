package cliapp

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/igun997/fastworks-mcp/internal/fastwork"
	"github.com/igun997/fastworks-mcp/internal/session"
)

// ErrUsage signals invalid invocation; callers should exit with status 2.
var ErrUsage = errors.New("usage")

// Version is set at build time with -ldflags.
var Version = "dev"

type env struct {
	stdout io.Writer
	stderr io.Writer
	stdin  io.Reader

	profile string
	jsonOut bool
}

type command struct {
	name    string
	summary string
	run     func(ctx context.Context, e *env, args []string) error
}

func commands() []command {
	return []command{
		{"login", "authenticate and store a session", runLogin},
		{"whoami", "show the authenticated seller profile", runWhoami},
		{"session", "inspect, refresh, or clear stored sessions", runSession},
		{"logout", "delete the stored session and cookies", runLogout},
		{"orders", "list seller orders by status", runOrders},
		{"order", "order detail, deliverables, quotations, buyer review", runOrder},
		{"services", "list your published services", runServices},
		{"service", "service CRUD: get, create, update, submit, visible, delete, upload", runService},
		{"withdrawals", "list withdrawals, balance, and payout accounts", runWithdrawals},
		{"stats", "seller scorecard, income, and product performance", runStats},
		{"chat", "rooms, history, send, read, unread", runChat},
		{"jobboard", "browse jobs and bid with freelance offers", runJobboard},
		{"rewards", "points, missions, claims, catalog, redeem", runRewards},
		{"watch", "stream realtime chat and order events", runWatch},
		{"presence", "send seller online presence check-in", runPresence},
		{"notifications", "list order and account notifications", runNotifications},
		{"graphql", "run a GraphQL query against api.fastwork.id", runGraphQL},
		{"api", "send an authenticated request to a Fastwork endpoint", runAPI},
		{"version", "print the CLI version", runVersion},
	}
}

// Run dispatches a subcommand.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, stdin io.Reader) error {
	e := &env{stdout: stdout, stderr: stderr, stdin: stdin, profile: session.DefaultProfile}

	root := flag.NewFlagSet("fastworks", flag.ContinueOnError)
	root.SetOutput(stderr)
	root.StringVar(&e.profile, "profile", envOr("FASTWORKS_PROFILE", session.DefaultProfile), "session profile name")
	root.BoolVar(&e.jsonOut, "json", false, "emit JSON output where supported")
	root.Usage = func() { printUsage(stderr, root) }

	if err := root.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return ErrUsage
	}
	rest := root.Args()
	if len(rest) == 0 {
		printUsage(stderr, root)
		return ErrUsage
	}

	name := rest[0]
	for _, cmd := range commands() {
		if cmd.name == name {
			return cmd.run(ctx, e, rest[1:])
		}
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n", name)
	printUsage(stderr, root)
	return ErrUsage
}

func printUsage(w io.Writer, root *flag.FlagSet) {
	fmt.Fprintf(w, "fastworks %s - Fastwork seller CLI\n\n", Version)
	fmt.Fprintln(w, "usage: fastworks [global flags] <command> [flags]")
	fmt.Fprintln(w, "\ncommands:")
	cmds := commands()
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].name < cmds[j].name })
	for _, cmd := range cmds {
		fmt.Fprintf(w, "  %-13s %s\n", cmd.name, cmd.summary)
	}
	fmt.Fprintln(w, "\nglobal flags:")
	root.PrintDefaults()
	fmt.Fprintln(w, "\nenvironment:")
	fmt.Fprintln(w, "  FASTWORK_EMAIL, FASTWORK_PASSWORD   login credentials")
	fmt.Fprintln(w, "  FASTWORKS_PROFILE                   default profile name")
	fmt.Fprintln(w, "  FASTWORKS_SESSION_DIR               session storage directory")
	fmt.Fprintln(w, "  FASTWORK_API_BASE, FASTWORK_SELLER_BASE, FASTWORK_AUTH_BASE")
	fmt.Fprintln(w, "  FASTWORK_CLIENT_ID, FASTWORK_CALLBACK_URL, FASTWORK_USER_AGENT")
	fmt.Fprintln(w, "  FASTWORK_TIMEOUT                    request timeout, e.g. 45s")
}

// newClient builds a client for the active profile.
func (e *env) newClient() (*fastwork.Client, *session.Store, error) {
	store, err := session.NewStore(e.profile)
	if err != nil {
		return nil, nil, err
	}
	client, err := fastwork.New(fastwork.DefaultConfig(), store)
	if err != nil {
		return nil, nil, err
	}
	return client, store, nil
}

// newFlagSet builds a subcommand flag set that also accepts the global flags,
// so `fastworks whoami --json` and `fastworks --json whoami` both work.
func newFlagSet(e *env, name string) *flag.FlagSet {
	fs := flag.NewFlagSet("fastworks "+name, flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	fs.StringVar(&e.profile, "profile", e.profile, "session profile name")
	fs.BoolVar(&e.jsonOut, "json", e.jsonOut, "emit JSON output where supported")
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(permuteArgs(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return flag.ErrHelp
		}
		return ErrUsage
	}
	return nil
}

// permuteArgs moves flags ahead of positional arguments. The standard flag
// package stops parsing at the first positional, so `api POST /path --data x`
// would otherwise silently ignore --data.
func permuteArgs(fs *flag.FlagSet, args []string) []string {
	flags := make([]string, 0, len(args))
	positional := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case len(arg) > 1 && strings.HasPrefix(arg, "-"):
			flags = append(flags, arg)
			name := strings.TrimLeft(arg, "-")
			if strings.Contains(name, "=") || isBoolFlag(fs, name) {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) == 0 {
		return flags
	}
	return append(flags, append([]string{"--"}, positional...)...)
}

func isBoolFlag(fs *flag.FlagSet, name string) bool {
	f := fs.Lookup(name)
	if f == nil {
		return false
	}
	boolFlag, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && boolFlag.IsBoolFlag()
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return fallback
}
