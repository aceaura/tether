package main

import (
	"flag"
	"fmt"
	"time"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/guimode"
	"github.com/aceaura/tether/internal/policy"
)

type agentFlags struct {
	relay   string
	policy  string
	mode    string
	ttl     time.Duration
	idle    time.Duration
	name    string
	version bool
}

func parseFlags(args []string, f config.File) (agentFlags, error) {
	fs := flag.NewFlagSet("tether-agent", flag.ContinueOnError)
	var out agentFlags
	fs.StringVar(&out.relay, "relay", f.Get("TETHER_RELAY_URL"), "relay endpoint: wss:// URL or tether1:<region>:<apiId> token")
	fs.StringVar(&out.policy, "policy", f.GetOr("auto", "TETHER_POLICY"), "execution policy: readonly | confirm | auto")
	fs.StringVar(&out.mode, "mode", f.GetOr("auto", "TETHER_MODE"), "session mode: auto | gui | shell (auto detects a graphical session)")
	fs.DurationVar(&out.ttl, "ttl", durationOr(f.GetOr("2h", "TETHER_TTL"), 2*time.Hour), "agent lifetime")
	fs.DurationVar(&out.idle, "idle", durationOr(f.GetOr("15m", "TETHER_IDLE_TIMEOUT"), 15*time.Minute), "exit after this much inactivity")
	fs.StringVar(&out.name, "name", "", "display label for this host (default: hostname)")
	fs.BoolVar(&out.version, "v", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return out, err
	}
	if fs.NArg() != 0 {
		return out, fmt.Errorf("unexpected argument %q (flags only, no positional args)", fs.Arg(0))
	}
	if out.version {
		return out, nil
	}
	if out.relay == "" {
		return out, fmt.Errorf("-relay is required (or set TETHER_RELAY_URL)")
	}
	if _, err := config.ParseRelayURL(out.relay); err != nil {
		return out, err
	}
	if _, err := policy.ParseMode(out.policy); err != nil {
		return out, err
	}
	if out.mode != "auto" && !guimode.Valid(out.mode) {
		return out, fmt.Errorf("invalid -mode %q (want auto, gui or shell)", out.mode)
	}
	if out.ttl <= 0 || out.idle <= 0 {
		return out, fmt.Errorf("-ttl and -idle must be positive")
	}
	return out, nil
}

func durationOr(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}
