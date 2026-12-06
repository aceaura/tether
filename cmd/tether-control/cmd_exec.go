package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/proto"
)

func runExec(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
	shell := fs.String("shell", "", "remote shell name (see tether-control info --shells)")
	cwd := fs.String("cwd", "", "remote working directory")
	timeout := fs.Int("timeout", 0, "command timeout in seconds")
	noWait := fs.Bool("no-wait", false, "fail immediately if the session is busy")
	if helpRequested(fs, args) {
		return ExitOK
	}
	// The command part MUST be separated by "--" so leading-dash remote
	// commands are not parsed as local flags (design §11).
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 {
		fmt.Fprintln(os.Stderr, "usage: tether-control exec [flags] -- <cmd...>  (the -- separator is required)")
		return ExitUsage
	}
	if err := fs.Parse(args[:sep]); err != nil {
		return flagParseExit(err)
	}
	cmdParts := args[sep+1:]
	if len(cmdParts) == 0 {
		fmt.Fprintln(os.Stderr, "tether-control exec: empty command after --")
		return ExitUsage
	}
	cmd := strings.Join(cmdParts, " ")

	c, ec := ensureClient(ctx)
	if ec != ExitOK {
		return ec
	}
	defer c.Close()

	t, ec := resolveTarget(ctx, c, *target)
	if ec != ExitOK {
		return ec
	}
	params := map[string]any{
		"target":  t,
		"cmd":     cmd,
		"shell":   *shell,
		"cwd":     *cwd,
		"timeout": *timeout,
		"client":  clientID(),
		"no_wait": *noWait,
	}
	// The RPC must outlive the command timeout plus the result wait buffer.
	to := *timeout
	if to <= 0 {
		to = proto.DefaultCmdTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(to)*time.Second+daemon.ResultWaitBuffer+daemon.RPCTimeout)
	defer cancel()

	var res proto.Result
	if err := c.Call(callCtx, "exec", params, &res); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	fmt.Println(FormatResult(res))
	return execExitCode(res, nil)
}
