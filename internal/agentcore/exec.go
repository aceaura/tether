package agentcore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/shell"
)

// handleCommand runs the fixed 9-step chain (design §10.2). An empty-ID
// Result means the message was dropped (duplicate or failed verification)
// and must not be sent.
func (a *Agent) handleCommand(ctx context.Context, c proto.Command) proto.Result {
	// 1. at-most-once: register consumption BEFORE executing.
	if a.dedupe.Seen(c.ID) {
		return proto.Result{}
	}
	// 2. signature + freshness.
	if err := proto.VerifyCommand(a.secret, c); err != nil {
		a.audit.Logf("REJECTED id=%s reason=%q", c.ID, err.Error())
		return proto.Result{}
	}
	// 3. single-concurrency gate (defense in depth; daemon serializes).
	release, busyReason := a.acquireGate(c.ID)
	if busyReason != "" {
		return a.reject(c, busyReason)
	}
	defer release()

	// 4. shell selection: explicit name must exist, no fallback.
	name := c.Shell
	if name == "" {
		name = a.caps.ShellDefault
	}
	sh, ok := a.caps.ShellByName(name)
	if !ok {
		return a.reject(c, fmt.Sprintf("unknown shell %s; available: %s",
			name, strings.Join(a.caps.ShellNames(), ", ")))
	}
	// 5. cwd validation: reject, never fall back.
	if c.Cwd != "" {
		if err := shell.ValidateCwd(c.Cwd); err != nil {
			return a.reject(c, err.Error())
		}
	}
	// 6. policy.
	if d := a.pol.Check(ctx, c); !d.Allow {
		return a.reject(c, d.Reason)
	}
	// 7. execute.
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = proto.DefaultCmdTimeout
	}
	if timeout > proto.MaxCmdTimeout {
		timeout = proto.MaxCmdTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	outcome, err := shell.Run(runCtx, shell.Request{
		Cmd:     c.Cmd,
		Shell:   sh,
		Cwd:     c.Cwd,
		Timeout: time.Duration(timeout) * time.Second,
	})
	if err != nil {
		return a.reject(c, err.Error())
	}
	// 8. truncate head+tail, spill full output to disk.
	stdout, stderr, truncated := proto.Truncate(outcome.Stdout, outcome.Stderr)
	res := proto.Result{
		ID:         c.ID,
		TS:         time.Now().Unix(),
		ExitCode:   outcome.ExitCode,
		Shell:      sh.Name,
		DurationMs: outcome.DurationMs,
		Stdout:     stdout,
		Stderr:     stderr,
		Truncated:  truncated,
		TimedOut:   outcome.TimedOut,
	}
	if truncated {
		if path, werr := a.writeFullOutput(c.ID, outcome.Stdout, outcome.Stderr); werr == nil {
			res.FullOutput = path
		} else {
			a.audit.Logf("ERROR full output spill: %v", werr)
		}
	}
	// 9. sign, audit, release.
	proto.SignResult(a.secret, &res)
	a.audit.Logf("EXEC id=%s exit=%d dur=%dms truncated=%v timed_out=%v",
		res.ID, res.ExitCode, res.DurationMs, res.Truncated, res.TimedOut)
	a.touchIdle()
	return res
}

// acquireGate is the shared single-concurrency gate for exec/input/screen.
// A non-empty reason means the gate is held; release must only be called when
// the reason is empty.
func (a *Agent) acquireGate(id string) (release func(), reason string) {
	if !a.busy.CompareAndSwap(false, true) {
		running, _ := a.runningID.Load().(string)
		return nil, fmt.Sprintf("busy: command %s still running", running)
	}
	a.runningID.Store(id)
	return func() {
		a.runningID.Store("")
		a.busy.Store(false)
	}, ""
}

func (a *Agent) writeFullOutput(id, stdout, stderr string) (string, error) {
	path := filepath.Join(a.sessDir, id+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(stdout); err != nil {
		return "", err
	}
	if _, err := f.WriteString(stderr); err != nil {
		return "", err
	}
	return path, nil
}

func (a *Agent) reject(c proto.Command, reason string) proto.Result {
	res := proto.Result{
		ID:       c.ID,
		TS:       time.Now().Unix(),
		ExitCode: -1,
		Shell:    c.Shell,
		Rejected: reason,
	}
	proto.SignResult(a.secret, &res)
	a.audit.Logf("REJECTED id=%s reason=%q", c.ID, reason)
	a.touchIdle()
	return res
}
