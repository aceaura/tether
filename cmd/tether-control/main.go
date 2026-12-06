// Command tether-control is the local CLI for the tether remote command bridge. It
// talks to the per-user tether-control-daemon over a local socket/pipe and never holds
// session keys itself (design §11).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/version"
)

// Reserved CLI exit codes (requirement 6.6). Remote command exit codes are
// passed through verbatim and are not part of this reserved set.
const (
	ExitOK        = 0
	ExitUsage     = 2
	ExitEmptyPool = 3
	ExitAmbiguous = 4
	ExitDaemon    = 5
	ExitConfig    = 6
	ExitRejected  = 7
	ExitOffline   = 8
	ExitBusy      = 9
	ExitIntegrity = 10
	ExitIO        = 11
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return ExitUsage
	}
	ctx := context.Background()
	switch args[0] {
	case "connect":
		return runConnect(ctx, args[1:])
	case "ls":
		return runLs(ctx, args[1:])
	case "info":
		return runInfo(ctx, args[1:])
	case "status":
		return runStatus(ctx, args[1:])
	case "exec":
		return runExec(ctx, args[1:])
	case "input":
		return runInput(ctx, args[1:])
	case "screen":
		return runScreen(ctx, args[1:])
	case "disconnect":
		return runDisconnect(ctx, args[1:])
	case "hold":
		return runHold(ctx, args[1:])
	case "release":
		return runRelease(ctx, args[1:])
	case "doctor":
		return runDoctor(ctx, args[1:])
	case "which":
		return runWhich(ctx, args[1:])
	case "daemon":
		return runDaemon(args[1:])
	case "daemon-stop":
		return runDaemonStop(ctx, args[1:])
	case "version":
		fmt.Println(version.Version)
		return ExitOK
	case "help", "-h", "--help":
		usage()
		return ExitOK
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", args[0])
		usage()
		return ExitUsage
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `tether-control — cross-platform remote command bridge

usage:
  tether-control connect <code> [--name N] [--relay URL]
  tether-control ls [--json]
  tether-control info [--target N] [--json] [--shells]
  tether-control status [--target N]
  tether-control exec [--target N] [--shell S] [--cwd D] [--timeout N] [--no-wait] -- <cmd...>
  tether-control input [--target N] [--json] -- <event...>
  tether-control screen [--target N] [--monitor I] [--level 0..3] [--o FILE] [--json]
  tether-control disconnect [--target N] [--all]
  tether-control hold [--target N] [--ttl 5m]
  tether-control release [--target N] [--token T]
  tether-control doctor
  tether-control which [--json]   # resolved absolute paths + source of the three binaries
  tether-control daemon            # run the daemon in the foreground (debug)
  tether-control daemon-stop
  tether-control version
`)
}

// helpRequested reports whether args ask for help (-h / -help / --help) before
// any "--" separator. It prints fs's usage so the caller returns ExitOK without
// doing any work: a help request must never run the subcommand (doctor -h used
// to run the whole self-check, daemon-stop -h would have stopped the daemon).
func helpRequested(fs *flag.FlagSet, args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "-help" || a == "--help" {
			fs.Usage()
			return true
		}
	}
	return false
}

// flagParseExit maps a flag parse failure to an exit code. flag.ErrHelp has
// already printed the usage, so a help request is a success; anything else is a
// usage error.
func flagParseExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return ExitOK
	}
	return ExitUsage
}

// exitCodeForError maps an RPC/transport error to a reserved exit code.
func exitCodeForError(err error) int {
	if err == nil {
		return ExitOK
	}
	var re *daemon.RPCError
	if errors.As(err, &re) {
		switch re.Code {
		case daemon.CodeNoSession:
			return ExitEmptyPool
		case daemon.CodeAmbiguousTarget:
			return ExitAmbiguous
		case daemon.CodeBusy, daemon.CodeQueueFull, daemon.CodeHeld:
			return ExitBusy
		case daemon.CodeOffline, "bad_ticket", "session_not_found", "peer_gone":
			return ExitOffline
		case daemon.CodeConfig:
			return ExitConfig
		}
	}
	return ExitDaemon
}

// execExitCode maps an exec outcome to the process exit code: an RPC error uses
// the reserved table, a rejected result is 7, otherwise the remote exit code is
// passed through verbatim (requirement 6.4/6.6). A negative remote code with no
// rejection (transport/agent failure) maps to offline (8).
func execExitCode(r proto.Result, err error) int {
	if err != nil {
		return exitCodeForError(err)
	}
	if r.Rejected != "" {
		return ExitRejected
	}
	if r.ExitCode < 0 {
		return ExitOffline
	}
	return r.ExitCode
}

// ensureClient connects to (or launches) the daemon, returning a client and an
// exit code (0 on success). It is a var so tests can assert that a help request
// never reaches the daemon.
var ensureClient = func(ctx context.Context) (*daemon.Client, int) {
	c, err := daemon.Ensure(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return nil, exitCodeForError(err)
	}
	return c, ExitOK
}

// resolveTarget applies --target > TETHER_TARGET > unique session. An empty
// pool exits 3, ambiguity exits 4 (requirement 11A.7/11A.8). The priority is
// unchanged by multi-session support (multi-session-desktop requirement 5.4).
func resolveTarget(ctx context.Context, c *daemon.Client, flagTarget string) (string, int) {
	if flagTarget != "" {
		return flagTarget, ExitOK
	}
	if env := os.Getenv("TETHER_TARGET"); env != "" {
		return env, ExitOK
	}
	var out struct {
		Sessions []daemon.SessionInfo `json:"sessions"`
	}
	if err := c.Call(ctx, "ls", nil, &out); err != nil {
		return "", exitCodeForError(err)
	}
	return pickTarget(out.Sessions)
}

// pickTarget resolves the implicit target from the session list: the sole
// session, or an explicit --target / TETHER_TARGET requirement. It is split out
// of resolveTarget so the multi-session discipline is unit-testable without a
// running daemon.
func pickTarget(sessions []daemon.SessionInfo) (string, int) {
	switch len(sessions) {
	case 0:
		fmt.Fprintln(os.Stderr, "session pool is empty — run: tether-control connect <code>")
		return "", ExitEmptyPool
	case 1:
		return sessions[0].Name, ExitOK
	default:
		names := make([]string, 0, len(sessions))
		for _, s := range sessions {
			names = append(names, s.Name)
		}
		fmt.Fprintf(os.Stderr, "multiple sessions; specify --target one of: %s\n", strings.Join(names, ", "))
		return "", ExitAmbiguous
	}
}

// clientID identifies the calling harness: TETHER_CLIENT → parent process name
// → "unknown" (requirement 11B.4).
func clientID() string {
	if v := os.Getenv("TETHER_CLIENT"); v != "" {
		return v
	}
	if n := parentName(); n != "" {
		return n
	}
	return "unknown"
}

// parentName best-effort reads the parent process name. On Linux it reads
// /proc/<ppid>/comm; other platforms fall back to "unknown" via clientID.
func parentName() string {
	ppid := os.Getppid()
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", ppid)); err == nil {
		return strings.TrimSpace(string(b))
	}
	return ""
}

// runDaemon runs the daemon in the foreground for debugging (design §11).
func runDaemon(args []string) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	if helpRequested(fs, args) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := daemon.Run(ctx, daemon.Options{}); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control daemon:", err)
		return ExitDaemon
	}
	return ExitOK
}

// runDaemonStop asks the running daemon to shut down.
func runDaemonStop(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("daemon-stop", flag.ContinueOnError)
	if helpRequested(fs, args) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	c, code := ensureClient(ctx)
	if code != ExitOK {
		return code
	}
	defer c.Close()
	if err := c.Call(ctx, "shutdown", nil, nil); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	fmt.Println("daemon stopped")
	return ExitOK
}
