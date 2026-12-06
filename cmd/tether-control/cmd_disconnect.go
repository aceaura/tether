package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/aceaura/tether/internal/daemon"
)

func runDisconnect(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("disconnect", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
	all := fs.Bool("all", false, "close every session")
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

	t := *target
	if !*all {
		var ec2 int
		t, ec2 = resolveTarget(ctx, c, *target)
		if ec2 != ExitOK {
			return ec2
		}
	}
	var out struct {
		Closed []string `json:"closed"`
	}
	callCtx, cancel := context.WithTimeout(ctx, daemon.RPCTimeout)
	defer cancel()
	if err := c.Call(callCtx, "disconnect", map[string]any{"target": t, "all": *all}, &out); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	if len(out.Closed) == 0 {
		fmt.Println("no sessions closed")
		return ExitOK
	}
	fmt.Println("closed:", strings.Join(out.Closed, ", "))
	return ExitOK
}
