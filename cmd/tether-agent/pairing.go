package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/term"
	"github.com/aceaura/tether/internal/transport/wss"
)

const maxCollisionRetries = 3

// pairLoop generates a pair code, shows it, and waits for the client to
// match. Unpaired codes rotate every pairTTL (requirement 8.1b); a
// pair_collision retries with a fresh code at most maxCollisionRetries
// times (requirement 8.1c). Network errors back off and retry.
func pairLoop(ctx context.Context, url string, ttl, pairTTL time.Duration, policyMode, label string) (*wss.Conn, wss.PairedInfo, error) {
	collisions := 0
	for {
		if ctx.Err() != nil {
			return nil, wss.PairedInfo{}, ctx.Err()
		}
		code, err := crypto.NewPairCode()
		if err != nil {
			return nil, wss.PairedInfo{}, err
		}
		showPairCode(code, policyMode, label, pairTTL)
		attemptCtx, cancel := context.WithTimeout(ctx, pairTTL)
		conn, info, err := wss.Hello(attemptCtx, wss.HelloOptions{URL: url, Code: code, TTL: ttl, PairTTL: pairTTL})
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
		default:
			term.Printf("[pair] relay unreachable: %v (retry in 3s)\n", err)
			select {
			case <-ctx.Done():
				return nil, wss.PairedInfo{}, ctx.Err()
			case <-time.After(3 * time.Second):
			}
		}
	}
}

func showPairCode(code, policyMode, label string, pairTTL time.Duration) {
	term.Println()
	term.Println("================================================")
	term.Printf("  PAIR CODE:  %s\n", crypto.FormatPairCode(code))
	term.Printf("  host: %s   policy: %s\n", label, policyMode)
	term.Printf("  valid %s; a fresh code prints if it expires\n", pairTTL)
	term.Println()
	term.Println("  On your local machine:")
	term.Printf("    tether-control connect %s\n", crypto.FormatPairCode(code))
	switch policyMode {
	case "readonly":
		term.Println("  Only read-only diagnostic commands will run.")
	case "confirm":
		term.Println("  Every command needs a y/n key press on this terminal.")
	case "auto":
		term.Println("  Commands run automatically (dangerous ones are blocked).")
	}
	term.Println("================================================")
}
