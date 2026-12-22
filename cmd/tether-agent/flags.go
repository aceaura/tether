package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"time"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/guimode"
)

// errRelayRequired triggers the interactive first-run setup on a terminal.
var errRelayRequired = errors.New("-relay is required (or set TETHER_RELAY_URL, or run 'tether-agent config')")

// Pair-code validity bounds. The lower bound keeps the agent's code rotation
// clear of the relay's per-IP hello budget (200 per 10 min); the upper bound
// keeps a pending slot inside the relay's idle-connection window.
const (
	minPairTTL = time.Minute
	maxPairTTL = 30 * time.Minute
)

type agentFlags struct {
	relay   string
	mode    string
	ttl     time.Duration
	idle    time.Duration
	pairTTL time.Duration
	name    string
	long    bool
	version bool
}

func parseFlags(args []string, f config.File) (agentFlags, error) {
	fs := flag.NewFlagSet("tether-agent", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage:\n  tether-agent [flags]\n  tether-agent config   interactive setup, saved to %s\n\nFlags:\n", config.Path())
		fs.PrintDefaults()
	}
	var out agentFlags
	fs.StringVar(&out.relay, "relay", f.Get("TETHER_RELAY_URL"), "relay endpoint: wss:// URL or tether1:<region>:<apiId> (env TETHER_RELAY_URL)")
	fs.StringVar(&out.mode, "mode", f.GetOr("auto", "TETHER_MODE"), "session mode: auto | gui | shell, auto detects a graphical session (env TETHER_MODE)")
	fs.DurationVar(&out.ttl, "ttl", durationOr(f.GetOr("2h", "TETHER_TTL"), 2*time.Hour), "agent lifetime (env TETHER_TTL); ignored with -long")
	fs.DurationVar(&out.idle, "idle", durationOr(f.GetOr("15m", "TETHER_IDLE_TIMEOUT"), 15*time.Minute), "exit after this much inactivity (env TETHER_IDLE_TIMEOUT); ignored with -long")
	fs.DurationVar(&out.pairTTL, "pair-ttl", durationOr(f.GetOr(crypto.PairCodeTTL.String(), "TETHER_PAIR_TTL"), crypto.PairCodeTTL), "pair code validity, 1m..30m; relays that predate this flag keep their own 5m default (env TETHER_PAIR_TTL)")
	fs.StringVar(&out.name, "name", f.Get("TETHER_NAME"), "display label for this host, default: hostname (env TETHER_NAME)")
	fs.BoolVar(&out.long, "long", false, "long-lived session: no -ttl / -idle limit, auto resume and re-pair until one side disconnects (env TETHER_LONG)")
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
	// TETHER_LONG is resolved after fs.Parse so -h / -v keep exiting 0 even
	// when the environment holds a malformed value.
	explicit := map[string]bool{}
	fs.Visit(func(fl *flag.Flag) { explicit[fl.Name] = true })
	if !explicit["long"] {
		if s := f.Get("TETHER_LONG"); s != "" {
			b, err := strconv.ParseBool(s)
			if err != nil {
				return out, fmt.Errorf("invalid TETHER_LONG %q (want true or false)", s)
			}
			out.long = b
		}
	}
	if out.relay == "" {
		return out, errRelayRequired
	}
	if _, err := config.ParseRelayURL(out.relay); err != nil {
		return out, err
	}
	if out.mode != "auto" && !guimode.Valid(out.mode) {
		return out, fmt.Errorf("invalid -mode %q (want auto, gui or shell)", out.mode)
	}
	// -ttl / -idle keep their positive-value contract even in long mode,
	// where they simply do not take effect (task 1.3).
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
