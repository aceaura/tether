package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/aceaura/tether/internal/daemon"
)

// runHold acquires (or renews) the exclusive harness hold on a target
// (design §9.7): tether-control hold --target X [--ttl 5m].
func runHold(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("hold", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
	ttl := fs.Duration("ttl", daemon.HoldDefaultTTL, "hold duration (truncated to the daemon max)")
	if helpRequested(fs, args) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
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
		"client":  clientID(),
		"ttl_sec": int(ttl.Seconds()),
	}
	callCtx, cancel := context.WithTimeout(ctx, daemon.RPCTimeout)
	defer cancel()
	var out struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := c.Call(callCtx, "hold", params, &out); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	fmt.Printf("token: %s\nexpires_at: %s\n", out.Token, out.ExpiresAt)
	return ExitOK
}
