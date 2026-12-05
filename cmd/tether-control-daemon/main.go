// Command tether-control-daemon is the per-user local session daemon. It holds session keys,
// WebSocket connections and nonce counters, and exposes a current-user-only
// local endpoint for the tether-control CLI (design §9).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/aceaura/tether/internal/daemon"
)

func main() {
	if _, err := parseFlags(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control-daemon:", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := daemon.Run(ctx, daemon.Options{}); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control-daemon:", err)
		os.Exit(1)
	}
}
