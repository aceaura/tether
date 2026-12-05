package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/term"
	"github.com/aceaura/tether/internal/version"
)

func main() {
	f, err := config.Load()
	if err != nil {
		term.Errln("config:", err)
		os.Exit(1)
	}
	fl, err := parseFlags(os.Args[1:], f)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		term.Errln("tether-agent:", err)
		os.Exit(2)
	}
	if fl.version {
		term.Println("tether-agent", version.Version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, fl); err != nil && ctx.Err() == nil {
		term.Errln("tether-agent:", err)
		os.Exit(1)
	}
}
