package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/aceaura/tether/internal/daemon"
)

// runRelease clears the exclusive hold on a target (design §9.7):
// tether-control release --target X [--token T]. The holder may omit --token; release
// is idempotent (no hold / no match prints released=false and exits 0).
func runRelease(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("release", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
	token := fs.String("token", "", "hold token (holder may omit)")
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
		"target": t,
		"token":  *token,
		"client": clientID(),
	}
	callCtx, cancel := context.WithTimeout(ctx, daemon.RPCTimeout)
	defer cancel()
	var out struct {
		Released bool `json:"released"`
	}
	if err := c.Call(callCtx, "release", params, &out); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	fmt.Printf("released: %t\n", out.Released)
	return ExitOK
}
