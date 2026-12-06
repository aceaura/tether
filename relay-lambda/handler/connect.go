package main

import (
	"context"
	"errors"

	relay "github.com/aceaura/tether/relay-lambda/store"
)

// handleConnect creates the unauthenticated CONN# record and applies the
// CONNECT-dimension per-IP budget. It MUST NOT deliver any message to this
// connection — the connection is not ready at $connect time (design.md
// §8.1). A rate-limited source gets no CONN# record, so every subsequent
// frame is rejected as unauthenticated.
//
// The budget is its own dimension (RLKindConnect), NOT the hello budget: a
// long-lived session redials on every resume, and those dials must not eat
// the hello budget that pairing depends on (requirement 4.5).
func handleConnect(ctx context.Context, r *Router, c Caller) error {
	if err := checkIP(ctx, r.Store, c.SourceIP, relay.RLKindConnect, r.connectMaxPerIP()); err != nil {
		var fe *frameError
		if errors.As(err, &fe) {
			logJSON(map[string]any{"route": "$connect", "conn": c.ConnID, "action": "connect", "result": "error", "code": fe.code})
			return nil
		}
		return err
	}
	return r.Store.PutConn(ctx, c.ConnID, relay.ConnAuthWindow)
}
