package main

import (
	"flag"
	"fmt"
	"time"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/guimode"
	"github.com/aceaura/tether/internal/policy"
)

// Pair-code validity bounds. The lower bound keeps the agent's code rotation
// clear of the relay's per-IP hello budget (20 per 10 min); the upper bound
// keeps a pending slot inside the relay's idle-connection window.
const (
	minPairTTL = time.Minute
	maxPairTTL = 30 * time.Minute
)

type agentFlags struct {
	relay        string
	policy       string
	mode         string
	ttl          time.Duration
	idle         time.Duration
	pairTTL      time.Duration
	name         string
	version      bool
	confirmStdio bool
	elevate      bool
}

func parseFlags(args []string, f config.File) (agentFlags, error) {
	fs := flag.NewFlagSet("tether-agent", flag.ContinueOnError)
	var out agentFlags
	fs.StringVar(&out.relay, "relay", f.Get("TETHER_RELAY_URL"), "relay endpoint: wss:// URL or tether1:<region>:<apiId> (env TETHER_RELAY_URL)")
	fs.StringVar(&out.policy, "policy", f.GetOr("auto", "TETHER_POLICY"), "execution policy: readonly | confirm | auto (env TETHER_POLICY)")
	fs.StringVar(&out.mode, "mode", f.GetOr("auto", "TETHER_MODE"), "session mode: auto | gui | shell, auto detects a graphical session (env TETHER_MODE)")
	fs.DurationVar(&out.ttl, "ttl", durationOr(f.GetOr("2h", "TETHER_TTL"), 2*time.Hour), "agent lifetime (env TETHER_TTL)")
	fs.DurationVar(&out.idle, "idle", durationOr(f.GetOr("15m", "TETHER_IDLE_TIMEOUT"), 15*time.Minute), "exit after this much inactivity (env TETHER_IDLE_TIMEOUT)")
	fs.DurationVar(&out.pairTTL, "pair-ttl", durationOr(f.GetOr(crypto.PairCodeTTL.String(), "TETHER_PAIR_TTL"), crypto.PairCodeTTL), "pair code validity, 1m..30m; relays that predate this flag keep their own 5m default (env TETHER_PAIR_TTL)")
	fs.StringVar(&out.name, "name", f.Get("TETHER_NAME"), "display label for this host, default: hostname (env TETHER_NAME)")
	fs.BoolVar(&out.version, "v", false, "print version and exit")
	fs.BoolVar(&out.confirmStdio, "confirm-stdio", false, "confirm prompts on stdout and keys from stdin (GUI hosts); requires -policy confirm")
	fs.BoolVar(&out.elevate, "elevate", false, "also start a second agent as administrator/root (<name>-admin, policy auto); the OS authorization prompt must be confirmed by the holder")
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
	if out.confirmStdio && out.policy != "confirm" {
		return out, fmt.Errorf("-confirm-stdio requires -policy confirm")
	}
	if out.mode != "auto" && !guimode.Valid(out.mode) {
		return out, fmt.Errorf("invalid -mode %q (want auto, gui or shell)", out.mode)
	}
	if out.ttl <= 0 || out.idle <= 0 {
		return out, fmt.Errorf("-ttl and -idle must be positive")
	}
	if out.pairTTL < minPairTTL || out.pairTTL > maxPairTTL {
		return out, fmt.Errorf("-pair-ttl must be between %s and %s", minPairTTL, maxPairTTL)
	}
	return out, nil
}

func durationOr(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}
