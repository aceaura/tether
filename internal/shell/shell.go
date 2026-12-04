// Package shell executes one command in a chosen remote shell and returns
// its decoded, ANSI-stripped output (design §6).
//
// Hard constraint (design §0): this package must NOT import
// internal/transport — the executor must be unit-testable without any
// network.
package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/proto"
)

// KillGraceTimeout is the grace period between SIGTERM and SIGKILL when
// killing a Unix process tree. It mirrors agent.KillGraceTimeout in the
// requirements constant contract table (3s); it lives here because
// agentcore imports shell, so the reverse import is forbidden.
const KillGraceTimeout = 3 * time.Second

// Request describes one command execution (design §6.1).
type Request struct {
	Cmd     string
	Shell   caps.Shell
	Cwd     string
	Timeout time.Duration
}

// Outcome is the result of one command execution (design §6.1).
type Outcome struct {
	Stdout     string
	Stderr     string
	ExitCode   int
	DurationMs int64
	TimedOut   bool
}

// treeKiller terminates the whole process tree of a started command.
// startProcess (run_unix.go / run_windows.go) builds it; close releases
// platform resources (on Windows it closes the Job Object, whose
// KILL_ON_JOB_CLOSE limit reaps any straggler still in the job).
type treeKiller interface {
	kill() error
	close()
}

// Run is the entry point for executing one command:
// Build → setProcAttr → Start → (Windows) assignJob + resumeAllThreads →
// collect output → killTree on timeout → DecodeOutput → Strip →
// NormalizeNewlines. On Windows the child starts CREATE_SUSPENDED and is
// only resumed after assignJob, so no grandchild can escape the job
// (design §6.4).
//
// Timeout defaults to proto.DefaultCmdTimeout and is capped at
// proto.MaxCmdTimeout (requirement 5.6). stdin is always nil, which Go
// connects to os.DevNull, so interactive commands cannot hang on input.
func Run(ctx context.Context, req Request) (Outcome, error) {
	argv, err := Build(req.Shell, req.Cmd)
	if err != nil {
		return Outcome{}, err
	}
	if err := ValidateCwd(req.Cwd); err != nil {
		return Outcome{}, err
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = proto.DefaultCmdTimeout * time.Second
	}
	if max := proto.MaxCmdTimeout * time.Second; timeout > max {
		timeout = max
	}

	c := exec.Command(argv[0], argv[1:]...)
	prepareCmdLine(c, req.Shell, argv)
	c.Stdin = nil // Go connects os.DevNull (design §6.3)
	c.Env = InjectEnv(ScrubEnv())
	c.Dir = req.Cwd

	// Locked buffers: if we ever abandon Wait (a straggler holding the
	// pipe open), reading the buffers must still be race-free.
	var stdout, stderr lockedBuffer
	c.Stdout = &stdout
	c.Stderr = &stderr

	// startProcess performs setProcAttr → Start → (Windows) assignJob →
	// resumeAllThreads; the Windows child runs only once it is in the job.
	tree, err := startProcess(c)
	if err != nil {
		return Outcome{}, err
	}
	defer tree.close()

	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-done:
	case <-timer.C:
		timedOut = true
		_ = tree.kill()
		select {
		case waitErr = <-done:
		case <-time.After(KillGraceTimeout + 2*time.Second):
			// A process that escaped the tree may still hold the pipes;
			// do not hang forever. Return what was collected so far.
		}
	case <-ctx.Done():
		// Caller cancellation: kill the tree as well, but this is not a
		// command timeout.
		_ = tree.kill()
		select {
		case waitErr = <-done:
		case <-time.After(KillGraceTimeout + 2*time.Second):
			// A process outside the tree may still hold the pipes; do
			// not hang forever. Return what was collected so far.
		}
	}

	cp := currentCodepage()
	out := Outcome{
		Stdout:     NormalizeNewlines(Strip(DecodeOutput(stdout.Bytes(), cp, req.Shell.Family))),
		Stderr:     NormalizeNewlines(Strip(DecodeOutput(stderr.Bytes(), cp, req.Shell.Family))),
		DurationMs: time.Since(start).Milliseconds(),
		TimedOut:   timedOut,
	}

	var exitErr *exec.ExitError
	switch {
	case timedOut:
		out.ExitCode = -1
		out.Stderr += fmt.Sprintf("\n[tether] killed after %s timeout\n", timeout)
	case waitErr == nil:
		out.ExitCode = 0
	case errors.As(waitErr, &exitErr):
		out.ExitCode = exitErr.ExitCode()
	default:
		out.ExitCode = -1
		out.Stderr += "\n[tether] exec error: " + waitErr.Error() + "\n"
	}
	return out, nil
}

// lockedBuffer is a bytes.Buffer safe for concurrent Write (exec's copy
// goroutines) and Bytes (Run, possibly after abandoning Wait).
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

// scrubKeys are the environment entries stripped from every executed
// command (design §6.1): a child process (`env`, a shell expansion, a
// crashing tool's debug dump) must never see pairing or relay secrets.
var scrubKeys = []string{
	"TETHER_SECRET",
	"TETHER_SECRET_FILE",
	"TETHER_PAIR_CODE",
	"TETHER_RELAY_URL",
}

// ScrubEnv returns os.Environ() with the four TETHER_* secret entries
// removed (ported from qcs-agent.scrubbedEnv). Comparison is
// case-insensitive because Windows environment names are.
func ScrubEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if matchesAny(name, scrubKeys) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// injectedEnv is the fixed non-interactive environment of design §6.3.
var injectedEnv = [][2]string{
	{"TERM", "dumb"},                      // no ANSI control sequences
	{"PAGER", "cat"},                      // less must not hang the process
	{"GIT_PAGER", "cat"},                  // same, git-specific
	{"GIT_TERMINAL_PROMPT", "0"},          // git must not prompt for credentials
	{"NO_COLOR", "1"},                     // generic no-color convention
	{"CLICOLOR", "0"},                     // BSD/macOS tools no-color
	{"DEBIAN_FRONTEND", "noninteractive"}, // apt must not open dialogs
	{"PYTHONUNBUFFERED", "1"},             // Python output not swallowed by buffering
	{"PYTHONIOENCODING", "utf-8"},         // deterministic Python output encoding
}

// InjectEnv appends the §6.3 non-interactive variables to base, overriding
// any existing entry with the same name.
func InjectEnv(base []string) []string {
	keys := make([]string, 0, len(injectedEnv))
	for _, kv := range injectedEnv {
		keys = append(keys, kv[0])
	}
	out := make([]string, 0, len(base)+len(injectedEnv))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if matchesAny(name, keys) {
			continue
		}
		out = append(out, kv)
	}
	for _, kv := range injectedEnv {
		out = append(out, kv[0]+"="+kv[1])
	}
	return out
}

func matchesAny(name string, keys []string) bool {
	for _, k := range keys {
		if strings.EqualFold(name, k) {
			return true
		}
	}
	return false
}

// ValidateCwd checks that dir exists and is enterable; a failure is
// returned so the upper layer can reject the command (requirement 4.6).
// An empty dir means "inherit the agent's working directory" and is valid.
func ValidateCwd(dir string) error {
	if dir == "" {
		return nil
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("cwd %q: %w", dir, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("cwd %q is not a directory", dir)
	}
	// Opening the directory verifies it is actually enterable, not just
	// visible in its parent's listing.
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("cwd %q not enterable: %w", dir, err)
	}
	return f.Close()
}
