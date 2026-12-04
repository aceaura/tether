package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// Harness exclusive-hold constants (requirements.md constant table, design
// §9.7, v1 task 19). The hold is a local cooperative lock between harnesses on
// this machine, not a security boundary.
const (
	// HoldDefaultTTL is the default hold duration when ttl_sec is omitted.
	HoldDefaultTTL = 5 * time.Minute
	// HoldMaxTTL caps the hold duration; larger requests are truncated to it.
	HoldMaxTTL = 1 * time.Hour
	// holdTokenBytes is the random token size (hex-encoded on the wire).
	holdTokenBytes = 16
)

// Hold is the exclusive harness lock on a session (design §9.7). It lives in
// memory only: disconnect/session close clears it and a daemon restart loses
// it.
type Hold struct {
	Client  string
	Token   string
	Expires time.Time
}

// holdLocked returns the live hold or nil, clearing an expired one. Caller
// holds s.mu.
func (s *Session) holdLocked() *Hold {
	if s.hold != nil && !time.Now().Before(s.hold.Expires) {
		s.hold = nil
	}
	return s.hold
}

// acquireHold installs or renews the hold for client (hold RPC, design §9.7).
// A live hold owned by a different client fails with code "held"; the same
// client re-holding renews with a fresh token and expiry. ttl <= 0 selects
// HoldDefaultTTL; ttl above HoldMaxTTL is truncated.
func (s *Session) acquireHold(client string, ttl time.Duration) (*Hold, error) {
	if ttl <= 0 {
		ttl = HoldDefaultTTL
	}
	if ttl > HoldMaxTTL {
		ttl = HoldMaxTTL
	}
	b := make([]byte, holdTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.holdLocked(); h != nil && h.Client != client {
		return nil, heldError(s.name, h)
	}
	s.hold = &Hold{Client: client, Token: hex.EncodeToString(b), Expires: time.Now().Add(ttl)}
	return s.hold, nil
}

// releaseHold clears the hold when the token matches or the caller is the
// holder (holder needs no token). No hold or no match returns false without
// error: release is idempotent (design §9.7).
func (s *Session) releaseHold(token, client string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.holdLocked()
	if h == nil {
		return false
	}
	if (token != "" && token == h.Token) || (client != "" && client == h.Client) {
		s.hold = nil
		return true
	}
	return false
}

// checkHold rejects an exec from a client other than the holder. It runs
// before queue.Acquire (design §9.7); the holder's own execs queue normally.
func (s *Session) checkHold(client string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.holdLocked(); h != nil && h.Client != client {
		return heldError(s.name, h)
	}
	return nil
}

func heldError(name string, h *Hold) *RPCError {
	return &RPCError{
		Code:    CodeHeld,
		Message: fmt.Sprintf("target %s held by %s until %s", name, h.Client, h.Expires.UTC().Format(time.RFC3339)),
	}
}
