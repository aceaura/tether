package main

import (
	"context"
	"errors"

	relay "github.com/aceaura/tether/relay-lambda/store"
)

// handleDisconnect marks the session side detached and retires the CONN#
// record. The SESS# record is deliberately kept so the peer can resume with
// its ticket (requirement 3A.4).
//
// An authed connection is not deleted but kept readable for
// relay.ConnByeGrace: API Gateway can deliver $disconnect before a bye frame
// the endpoint already sent, and without the record that bye becomes
// err{unauthenticated}, so the session is never closed and a short-lived
// agent keeps running until its TTL (D-18). The detach itself only applies
// while this connection is still the one bound to the role, so a retried or
// late $disconnect cannot detach a side that already resumed elsewhere.
func handleDisconnect(ctx context.Context, r *Router, c Caller) error {
	ci, err := r.Store.GetConn(ctx, c.ConnID)
	switch {
	case err == nil:
		if ci.Sid != "" && ci.Role != "" {
			if merr := r.Store.MarkDetachedConn(ctx, ci.Sid, ci.Role, c.ConnID); merr != nil {
				return merr
			}
		}
		if ci.State == relay.ConnAuthed {
			return r.Store.LingerConn(ctx, c.ConnID, relay.ConnByeGrace)
		}
	case errors.Is(err, relay.ErrNoConn):
		// Unknown/expired connection: nothing to detach.
	default:
		return err
	}
	return r.Store.DeleteConn(ctx, c.ConnID)
}
