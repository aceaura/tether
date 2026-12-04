package main

import (
	"context"
	"errors"

	relay "github.com/aceaura/tether/relay-lambda/store"
)

// handleDisconnect clears the CONN# record and marks the session side
// detached. The SESS# record is deliberately kept so the peer can resume
// with its ticket (requirement 3A.4).
func handleDisconnect(ctx context.Context, r *Router, c Caller) error {
	ci, err := r.Store.GetConn(ctx, c.ConnID)
	switch {
	case err == nil:
		if ci.Sid != "" && ci.Role != "" {
			if merr := r.Store.MarkDetached(ctx, ci.Sid, ci.Role); merr != nil {
				return merr
			}
		}
	case errors.Is(err, relay.ErrNoConn):
		// Unknown/expired connection: nothing to detach.
	default:
		return err
	}
	return r.Store.DeleteConn(ctx, c.ConnID)
}
