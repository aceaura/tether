package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/aceaura/tether/internal/agentcore"
	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/guimode"
	"github.com/aceaura/tether/internal/policy"
	"github.com/aceaura/tether/internal/term"
	"github.com/aceaura/tether/internal/version"
)

// run wires pairing → capability probe → Agent → Run (design §10.4).
func run(ctx context.Context, fl agentFlags) error {
	url, err := config.ParseRelayURL(fl.relay)
	if err != nil {
		return err
	}
	if fl.elevate {
		stop := startElevated(fl)
		defer stop()
	}
	mode, err := policy.ParseMode(fl.policy)
	if err != nil {
		return err
	}
	var tty policy.TTY
	polOut := io.Writer(term.Out)
	if mode == policy.ModeConfirm {
		if fl.confirmStdio {
			tty = policy.NewStdioTTY(os.Stdin, os.Stdout)
			polOut = nil // prompt already goes to stdout via the tty; avoid double write
		} else {
			tty, err = policy.OpenTTY()
			if err != nil {
				return fmt.Errorf("confirm policy requires an interactive terminal: %w", err)
			}
		}
		defer tty.Close()
	}
	pol, err := policy.New(mode, polOut, tty)
	if err != nil {
		return err
	}
	audit, warn := agentcore.NewAudit(config.AuditPath())
	if warn != nil {
		term.Errln("warning:", warn)
	}
	if mode == policy.ModeAuto {
		msg := "WARNING: policy=auto — commands execute without per-command confirmation; the dangerous-command blacklist is a safety net, not a security boundary."
		term.Errln(msg)
		audit.Logf("%s", msg)
	}

	label := fl.name
	if label == "" {
		label, _ = os.Hostname()
	}
	conn, info, err := pairLoop(ctx, url, fl.ttl, fl.pairTTL, fl.policy, label)
	if err != nil {
		return err
	}
	sessMode := fl.mode
	if sessMode == "auto" {
		sessMode = guimode.Detect()
	}
	term.Println("mode:", sessMode)
	c := caps.Probe(ctx, caps.Options{
		Policy:       fl.policy,
		Mode:         sessMode,
		AgentVersion: version.Version,
		TTLLeftSec:   int64(fl.ttl.Seconds()),
	})
	if fl.name != "" {
		c.Hostname = fl.name
	}
	for _, w := range c.ProbeWarnings {
		audit.Logf("PROBE WARNING %s", w)
	}
	a, err := agentcore.New(agentcore.Options{
		Transport: conn,
		Policy:    pol,
		Caps:      c,
		Audit:     audit,
		Secret:    info.Session.HMACSecret(),
		TTL:       fl.ttl,
		Idle:      fl.idle,
		OnResult:  ShowResult,
	})
	if err != nil {
		return err
	}
	return a.Run(ctx)
}
