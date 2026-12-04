package main

import (
	"context"
	"errors"

	"github.com/aceaura/tether/internal/wire"
	relay "github.com/aceaura/tether/relay-lambda/store"
)

// checkIP wraps Store.Hit and translates ErrRateLimited into an
// err{rate_limited} outcome for the caller's connection.
func checkIP(ctx context.Context, s *relay.Store, ip, kind string, max int) error {
	err := s.Hit(ctx, ip, kind, max)
	if errors.Is(err, relay.ErrRateLimited) {
		return errf(wire.CodeRateLimited, "too many attempts from this IP; back off and retry")
	}
	return err
}
