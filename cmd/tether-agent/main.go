package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/version"
)

func main() {
	f, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	fl, err := parseFlags(os.Args[1:], f)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tether-agent:", err)
		os.Exit(2)
	}
	if fl.version {
		fmt.Println("tether-agent", version.Version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, fl); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "tether-agent:", err)
		os.Exit(1)
	}
}
