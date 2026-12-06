package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/term"
	"github.com/aceaura/tether/internal/transport/wss"
	"github.com/aceaura/tether/internal/wire"
)

const maxCollisionRetries = 3

// Re-pair pacing. The base/cap/jitter are package variables so tests can
// shrink them; production values keep a long-lived agent from resonating with
// the relay's 10-minute per-IP quota window (requirement 3.6).
var (
	rePairBase   = time.Second
	rePairCap    = 60 * time.Second
	rePairJitter = 0.2
	quotaWindow  = wss.QuotaWindow
)

// rePairDelay is the wait before re-pair attempt n: exponential from
// rePairBase, capped at rePairCap, with ±rePairJitter so several sessions
// behind one IP never retry in lockstep.
func rePairDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 16 {
		attempt = 16
	}
	nominal := rePairBase << attempt
	if nominal <= 0 || nominal > rePairCap {
		nominal = rePairCap
	}
	j := 1 - rePairJitter + 2*rePairJitter*rand.Float64()
	return time.Duration(float64(nominal) * j)
}

// quotaDelay waits out the relay quota window plus jitter, used when hello
// itself is answered with rate_limited / unauthenticated.
func quotaDelay() time.Duration {
	return time.Duration(float64(quotaWindow) * (1 + rePairJitter*rand.Float64()))
}

// sleepCtx waits d unless ctx ends first; it reports whether the wait
// completed.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// isQuotaErr reports whether err is a relay rate-limit / auth-window reply.
func isQuotaErr(err error) bool {
	var fe *wss.FrameError
	if !errors.As(err, &fe) {
		return false
	}
	return fe.Code == wire.CodeRateLimited || fe.Code == wire.CodeUnauthenticated
}

// pairLoop generates a pair code, shows it, and waits for the client to
// match. Unpaired codes rotate every pairTTL (requirement 8.1b); a
// pair_collision retries with a fresh code at most maxCollisionRetries
// times (requirement 8.1c). Network errors back off and retry. In long mode
// the hello frame asks for a long lease. A quota / auth-window reply always
// waits out the relay window instead of retrying every 3s, in both modes:
// hammering a rate-limited relay keeps the per-IP window anchored and burns
// the hello budget (requirements 1.8, 3.6).
func pairLoop(ctx context.Context, url string, ttl, pairTTL time.Duration, label string, long bool) (*wss.Conn, wss.PairedInfo, error) {
	collisions := 0
	attempt := 0
	for {
		if ctx.Err() != nil {
			return nil, wss.PairedInfo{}, ctx.Err()
		}
		code, err := crypto.NewPairCode()
		if err != nil {
			return nil, wss.PairedInfo{}, err
		}
		showPairCode(code, label, pairTTL, long)
		attemptCtx, cancel := context.WithTimeout(ctx, pairTTL)
		conn, info, err := wss.Hello(attemptCtx, wss.HelloOptions{
			URL: url, Code: code, TTL: ttl, PairTTL: pairTTL,
			Options: wss.Options{Long: long},
		})
		cancel()
		if err == nil {
			fmt.Printf("\n[paired] session %s established\n", info.Sid)
			return conn, info, nil
		}
		if ctx.Err() != nil {
			return nil, wss.PairedInfo{}, ctx.Err()
		}
		switch {
		case errors.Is(err, wss.ErrPairCollision):
			collisions++
			if collisions > maxCollisionRetries {
				return nil, wss.PairedInfo{}, fmt.Errorf("pair code collision %d times, giving up: %w", collisions, err)
			}
			term.Printf("[pair] code collision, regenerating (%d/%d)\n", collisions, maxCollisionRetries)
		case errors.Is(err, context.DeadlineExceeded):
			term.Println("[pair] code expired unpaired, rotating")
		case isQuotaErr(err):
			wait := quotaDelay()
			term.Printf("[pair] relay quota/auth window: %v (waiting %s, not exiting)\n", err, wait.Round(time.Second))
			if !sleepCtx(ctx, wait) {
				return nil, wss.PairedInfo{}, ctx.Err()
			}
			attempt++
		default:
			wait := 3 * time.Second
			if long {
				wait = rePairDelay(attempt)
				attempt++
			}
			term.Printf("[pair] relay unreachable: %v (retry in %s)\n", err, wait.Round(time.Millisecond))
			if !sleepCtx(ctx, wait) {
				return nil, wss.PairedInfo{}, ctx.Err()
			}
		}
	}
}

func showPairCode(code, label string, pairTTL time.Duration, long bool) {
	term.Println()
	term.Println("================================================")
	term.Printf("  PAIR CODE:  %s\n", crypto.FormatPairCode(code))
	term.Printf("  host: %s\n", label)
	if long {
		term.Println("  session: LONG-LIVED (no TTL / idle timeout; reconnects until one side disconnects)")
	} else {
		term.Printf("  valid %s; a fresh code prints if it expires\n", pairTTL)
	}
	term.Println()
	term.Println("  On your local machine:")
	term.Printf("    tether-control connect %s\n", crypto.FormatPairCode(code))
	term.Println("================================================")
}

// longAware is implemented by *wss.Conn so the re-pair loop can re-read the
// relay's echoed mode after a resume.
type longAware interface{ Long() bool }

var _ longAware = (*wss.Conn)(nil)
