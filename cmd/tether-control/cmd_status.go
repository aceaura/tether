package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/aceaura/tether/internal/daemon"
)

func runStatus(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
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
	var out struct {
		State         string `json:"state"`
		Long          bool   `json:"long"`
		Invalid       bool   `json:"invalid"`
		InvalidReason string `json:"invalid_reason"`
		LastHBAgeMS   int64  `json:"last_hb_age_ms"`
		UptimeS       int64  `json:"uptime_sec"`
		TTLLeftS      int64  `json:"ttl_left_sec"`
	}
	callCtx, cancel := context.WithTimeout(ctx, daemon.RPCTimeout)
	defer cancel()
	if err := c.Call(callCtx, "status", map[string]string{"target": t}, &out); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	age := time.Duration(out.LastHBAgeMS) * time.Millisecond
	fmt.Printf("%s: %s\n", t, out.State)
	fmt.Printf("  session mode: %s\n", sessionModeText(out.Long))
	fmt.Printf("  last heartbeat: %s ago\n", age.Round(time.Second))
	fmt.Printf("  uptime: %ds  ttl_left: %s\n", out.UptimeS, ttlText(out.Long, out.TTLLeftS))
	if out.Invalid {
		fmt.Printf("  session invalid (%s) — the relay no longer holds this session; re-pair: tether-control connect <code>\n", out.InvalidReason)
	} else if out.State == "OFFLINE" {
		fmt.Println("  session offline — re-pair: tether-control connect <code>")
	}
	return ExitOK
}
