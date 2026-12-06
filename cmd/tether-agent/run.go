package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/aceaura/tether/internal/agentcore"
	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/guimode"
	"github.com/aceaura/tether/internal/term"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/transport/wss"
	"github.com/aceaura/tether/internal/version"
)

// longDowngradeNotice is printed once when the agent asked for a long-lived
// session but the relay did not echo `long` in paired (multi-session-desktop
// requirement 3.5 / design §wire "两端判定规则").
const longDowngradeNotice = "[long] relay 未回显 long：relay 不支持长期租约或会话已失效，已降级为重新配对 " +
	"(this session runs as a temporary one: -ttl / -idle apply)"

// rePairNotice is printed whenever a long-lived session has to pair again
// because the relay permanently rejected the previous one.
const rePairNotice = "[long] relay 不支持长期租约或会话已失效，已降级为重新配对"

// sessionDeps injects the pairing / probing / agent steps so the long-lived
// re-pair loop is unit-testable without touching any relay.
type sessionDeps struct {
	pair     func(ctx context.Context, url string, ttl, pairTTL time.Duration, label string, long bool) (transport.Transport, wss.PairedInfo, error)
	probe    func(ctx context.Context, opt caps.Options) caps.Capabilities
	runAgent func(ctx context.Context, tr transport.Transport, info wss.PairedInfo, c caps.Capabilities, fl agentFlags, long bool, audit *agentcore.Audit) (reason string, err error)
}

func defaultDeps() sessionDeps {
	return sessionDeps{
		pair: func(ctx context.Context, url string, ttl, pairTTL time.Duration, label string, long bool) (transport.Transport, wss.PairedInfo, error) {
			c, info, err := pairLoop(ctx, url, ttl, pairTTL, label, long)
			if err != nil {
				return nil, wss.PairedInfo{}, err
			}
			return c, info, nil
		},
		probe: caps.Probe,
		runAgent: func(ctx context.Context, tr transport.Transport, info wss.PairedInfo, c caps.Capabilities, fl agentFlags, long bool, audit *agentcore.Audit) (string, error) {
			a, err := agentcore.New(agentcore.Options{
				Transport: tr,
				Caps:      c,
				Audit:     audit,
				Secret:    info.Session.HMACSecret(),
				TTL:       fl.ttl,
				Idle:      fl.idle,
				Long:      long,
				OnResult:  ShowResult,
			})
			if err != nil {
				return "setup_error", err
			}
			runErr := a.Run(ctx)
			if te := a.TerminalErr(); te != nil {
				return a.StopReason(), te
			}
			return a.StopReason(), runErr
		},
	}
}

// run wires pairing → capability probe → Agent → Run (design §10.4).
func run(ctx context.Context, fl agentFlags) error {
	return sessionLoop(ctx, fl, defaultDeps())
}

// sessionLoop pairs once and runs the agent. In long mode it wraps the
// pairing in a re-pair loop: a permanent relay rejection (session_not_found /
// bad_ticket) or a lost session makes it pair again with a fresh code
// (backoff + jitter), while quota / auth-window replies wait out the relay
// window instead of ending the process (requirements 3.4, 3.5, 3.6).
func sessionLoop(ctx context.Context, fl agentFlags, d sessionDeps) error {
	url, err := config.ParseRelayURL(fl.relay)
	if err != nil {
		return err
	}
	boot, warn := agentcore.NewAudit(config.AuditPath())
	if warn != nil {
		term.Errln("warning:", warn)
	}
	// boot stays open for loop-level events (probe warnings, downgrade and
	// re-pair notices); each session gets its own handle because agentcore
	// closes the audit it was given.
	defer func() { _ = boot.Close() }()

	label := fl.name
	if label == "" {
		label, _ = os.Hostname()
	}
	sessMode := fl.mode
	if sessMode == "auto" {
		sessMode = guimode.Detect()
	}
	term.Println("mode:", sessMode)
	c := d.probe(ctx, caps.Options{
		Mode:         sessMode,
		AgentVersion: version.Version,
		TTLLeftSec:   int64(fl.ttl.Seconds()),
		Long:         fl.long,
	})
	if fl.name != "" {
		c.Hostname = fl.name
	}
	for _, w := range c.ProbeWarnings {
		boot.Logf("PROBE WARNING %s", w)
	}

	attempt := 0
	noticed := false
	for {
		tr, info, err := d.pair(ctx, url, fl.ttl, fl.pairTTL, label, fl.long)
		if err != nil {
			if !fl.long || ctx.Err() != nil {
				return err
			}
			// Long mode never exits on a pairing failure: back off and pair
			// again with a fresh code.
			wait := rePairDelay(attempt)
			attempt++
			term.Printf("[long] pairing failed: %v (re-pairing in %s)\n", err, wait.Round(time.Millisecond))
			boot.Logf("LONG RE-PAIR wait=%s err=%v", wait.Round(time.Millisecond), err)
			if !sleepCtx(ctx, wait) {
				return nil
			}
			continue
		}
		attempt = 0

		// The relay echo is authoritative: without it this session runs as a
		// temporary one (design §wire).
		effective := fl.long && info.Long
		if fl.long && !effective && !noticed {
			noticed = true
			term.Println(longDowngradeNotice)
			boot.Logf("LONG DOWNGRADED reason=relay_did_not_echo_long")
		}
		sessCaps := c
		sessCaps.Long = effective

		// One Audit per session: agentcore closes it on exit, so a re-pair
		// must reopen the append-only file.
		audit, warn := agentcore.NewAudit(config.AuditPath())
		if warn != nil {
			term.Errln("warning:", warn)
		}
		if effective {
			audit.Logf("LONG mode=requested relay_echo=true")
		} else if fl.long {
			audit.Logf("LONG DOWNGRADED reason=relay_did_not_echo_long")
		}
		reason, runErr := d.runAgent(ctx, tr, info, sessCaps, fl, effective, audit)
		_ = audit.Close()
		if reason == "setup_error" {
			return runErr
		}
		if !fl.long {
			return runErr
		}
		if ctx.Err() != nil {
			return nil // user stopped the process
		}
		if reason == "peer_bye" || errors.Is(runErr, wss.ErrPeerBye) {
			return nil // the other side disconnected on purpose (requirement 3.8)
		}
		if la, ok := tr.(longAware); ok && !la.Long() && !noticed {
			noticed = true
			term.Println(longDowngradeNotice)
			boot.Logf("LONG DOWNGRADED reason=relay_did_not_echo_long")
		}
		wait := rePairDelay(attempt)
		attempt++
		if errors.Is(runErr, wss.ErrRePairRequired) {
			term.Printf("%s (relay rejected the session: %v)\n", rePairNotice, runErr)
		} else {
			term.Printf("[long] session ended (reason=%s): %v — re-pairing in %s\n",
				reason, runErr, wait.Round(time.Millisecond))
		}
		boot.Logf("LONG RE-PAIR reason=%s wait=%s err=%v", reason, wait.Round(time.Millisecond), runErr)
		if !sleepCtx(ctx, wait) {
			return nil
		}
	}
}
