package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
)

var (
	inputEnsure  = ensureClient
	inputResolve = resolveTarget
	inputCaps    = fetchCaps
	inputCall    = callInput
)

func callInput(ctx context.Context, c *daemon.Client, params map[string]any, out *proto.InputResult) error {
	return c.Call(ctx, "input", params, out)
}

func runInput(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("input", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
	purpose := fs.String("purpose", "", "what this input is for, in plain words (shown in both logs instead of the raw events)")
	asJSON := fs.Bool("json", false, "print result as JSON")
	if helpRequested(fs, args) {
		return ExitOK
	}
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 {
		fmt.Fprintln(os.Stderr, "usage: tether-control input [flags] -- <event...>  (the -- separator is required)")
		return ExitUsage
	}
	if err := fs.Parse(args[:sep]); err != nil {
		return flagParseExit(err)
	}
	tokens := args[sep+1:]
	if len(tokens) == 0 {
		fmt.Fprintln(os.Stderr, "tether-control input: empty event list after --")
		return ExitUsage
	}
	// Syntax parses locally before any daemon contact (requirement 8.2).
	ev, err := inputspec.ParseEvents(tokens)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tether-control input:", err)
		return ExitUsage
	}

	c, ec := inputEnsure(ctx)
	if ec != ExitOK {
		return ec
	}
	defer c.Close()
	t, ec := inputResolve(ctx, c, *target)
	if ec != ExitOK {
		return ec
	}
	cp, err := inputCaps(ctx, c, t)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	if !cp.Input.Supported {
		fmt.Fprintf(os.Stderr, "tether-control input: unsupported on remote: %s\n", reasonOrDash(cp.Input.Reason))
		return ExitRejected
	}
	if err := inputspec.Validate(ev, virtualRectOf(cp)); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control input:", err)
		return ExitUsage
	}

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(proto.MaxOpTimeout)*time.Second+daemon.ResultWaitBuffer+daemon.RPCTimeout)
	defer cancel()
	var res proto.InputResult
	if err := inputCall(callCtx, c, map[string]any{"target": t, "events": ev, "client": clientID(), "purpose": proto.ClampPurpose(*purpose)}, &res); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	if res.Rejected != "" {
		fmt.Fprintf(os.Stderr, "tether-control input: rejected: %s\n", res.Rejected)
		return ExitRejected
	}
	if *asJSON {
		printJSON(map[string]any{"injected": res.Injected, "exit": res.ExitCode})
	} else {
		fmt.Printf("injected %d\n", res.Injected)
	}
	if res.ExitCode < 0 {
		return ExitOffline
	}
	return res.ExitCode
}

func virtualRectOf(cp caps.Capabilities) inputspec.Rect {
	rects := make([]inputspec.Rect, 0, len(cp.Screen.Monitors))
	for _, m := range cp.Screen.Monitors {
		rects = append(rects, inputspec.Rect{X: m.X, Y: m.Y, W: m.W, H: m.H})
	}
	return inputspec.UnionRect(rects)
}
