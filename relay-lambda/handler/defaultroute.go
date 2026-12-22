package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi/types"

	"github.com/aceaura/tether/internal/wire"
	relay "github.com/aceaura/tether/relay-lambda/store"
)

// Sizes mirrored from the contract table. The relay MUST NOT import
// internal/crypto, so crypto.TicketBytes is mirrored here; sid is 16 random
// bytes rendered as 32 hex chars.
const (
	ticketBytes = 32 // mirrors crypto.TicketBytes
	sidBytes    = 16

	// replayDeleteBatch flushes OUTBOX deletes during resume replay every
	// N delivered chunks; mirrors the DynamoDB BatchWriteItem limit so each
	// flush is exactly one batch and a mid-replay failure never strands an
	// unbounded delivered prefix (task 18).
	replayDeleteBatch = 25
)

// handleDefault is the single data-plane entry: decode → GetConn → enforce
// the §3.2 connection state machine → dispatch.
func handleDefault(ctx context.Context, r *Router, c Caller, ev events.APIGatewayWebsocketProxyRequest) error {
	start := time.Now()
	f, derr := wire.Decode([]byte(ev.Body))
	if derr != nil {
		// Distinguish a version mismatch (bad_version) from other malformed
		// frames without ever logging the body.
		var raw wire.Frame
		if json.Unmarshal([]byte(ev.Body), &raw) == nil {
			switch raw.T {
			case wire.TypeHello, wire.TypePair, wire.TypeResume:
				if raw.V != wire.ProtocolVersion {
					return errf(wire.CodeBadVersion, fmt.Sprintf("protocol version %d not supported; upgrade", raw.V))
				}
			}
		}
		return errf(wire.CodeInternal, "malformed frame")
	}

	ci, err := r.Store.GetConn(ctx, c.ConnID)
	if err != nil {
		if errors.Is(err, relay.ErrNoConn) {
			return errf(wire.CodeUnauthenticated, "connection unknown or auth window elapsed; reconnect")
		}
		return err
	}

	if !allowedInState(ci.State, f.T) {
		// Protocol violation: err{unauthenticated} then close the connection
		// (design.md §3.2).
		logViolation(c, ci, f, start)
		if c.Poster != nil {
			_ = c.Poster.PostErr(ctx, c.ConnID, wire.CodeUnauthenticated, "frame not allowed in connection state "+ci.State)
			_ = c.Poster.Close(ctx, c.ConnID)
		}
		_ = r.Store.DeleteConn(ctx, c.ConnID)
		return nil
	}

	if logLevel == "debug" {
		logJSON(map[string]any{
			"route": "$default", "conn": c.ConnID, "sid": f.Sid, "action": string(f.T),
			"mid": f.MsgID, "seq": f.Seq, "size": len(ev.Body), "result": "ok",
			"latency_ms": time.Since(start).Milliseconds(),
		})
	}

	switch f.T {
	case wire.TypeHello:
		return onHello(ctx, r.Store, c, f)
	case wire.TypePair:
		return onPair(ctx, r, c, f)
	case wire.TypeResume:
		return onResume(ctx, r, c, f)
	case wire.TypeHS:
		return onHS(ctx, r, c, f)
	case wire.TypeData:
		return onData(ctx, r.Store, c, f)
	case wire.TypeErr:
		// Endpoint feedback (e.g. reassembly_failed, requirement 3A.2):
		// forward to the peer exactly like data (design §3.2).
		return onData(ctx, r.Store, c, f)
	case wire.TypePing:
		return onPing(ctx, r.Store, c)
	case wire.TypeBye:
		return onBye(ctx, r.Store, c, f)
	default:
		return errf(wire.CodeInternal, "unsupported frame type")
	}
}

func logViolation(c Caller, ci relay.ConnItem, f wire.Frame, start time.Time) {
	logJSON(map[string]any{
		"route": "$default", "conn": c.ConnID, "sid": ci.Sid, "action": string(f.T),
		"result": "error", "code": wire.CodeUnauthenticated,
		"latency_ms": time.Since(start).Milliseconds(),
	})
}

// allowedInState is the §3.2 state machine: new → hello|pair|resume,
// pending → hs|ping|bye (hs is agent-only by construction: pending is reached
// via hello), authed → data|hs|ping|bye|err (err is endpoint feedback such as
// reassembly_failed, forwarded to the peer like data; hs is the live Noise
// exchange, §4.5).
func allowedInState(state string, t wire.Type) bool {
	switch state {
	case relay.ConnNew:
		return t == wire.TypeHello || t == wire.TypePair || t == wire.TypeResume
	case relay.ConnPending:
		return t == wire.TypeHS || t == wire.TypePing || t == wire.TypeBye
	case relay.ConnAuthed:
		return t == wire.TypeData || t == wire.TypeHS || t == wire.TypePing || t == wire.TypeBye || t == wire.TypeErr
	default:
		return false
	}
}

// onHello registers the pairing slot for the agent and replies hello_ok.
// Since v2 the sid is generated here (the Noise prologue binds it) and
// returned in hello_ok so the agent can derive its PSK before the match.
// hello.long is carried through the slot to onPair, where the session record
// (and therefore the lease) is created.
func onHello(ctx context.Context, s *relay.Store, c Caller, f wire.Frame) error {
	if f.V != wire.ProtocolVersion {
		return errf(wire.CodeBadVersion, "unsupported protocol version")
	}
	if err := checkIP(ctx, s, c.SourceIP, relay.RLKindHello, relay.HelloMaxPerIP); err != nil {
		return err
	}
	sid, err := newSid()
	if err != nil {
		return err
	}
	pairTTL := relay.PairCodeTTL
	if f.PTTLSec > 0 {
		req := time.Duration(f.PTTLSec) * time.Second
		if req < relay.MinPairTTL {
			req = relay.MinPairTTL
		}
		if req > relay.MaxPairTTL {
			req = relay.MaxPairTTL
		}
		pairTTL = req
	}
	err = s.CreatePair(ctx, f.PairHash, c.ConnID, sid, f.TTLSec, int64(pairTTL.Seconds()), f.Long)
	if errors.Is(err, relay.ErrPairExists) {
		return errf(wire.CodePairCollision, "pair_hash already registered; rotate the code and retry")
	}
	if err != nil {
		return err
	}
	exp := time.Now().Add(pairTTL).Unix()
	if err := s.PendingConn(ctx, c.ConnID, f.PairHash, exp); err != nil {
		return err
	}
	return c.Poster.Post(ctx, c.ConnID, wire.Frame{T: wire.TypeHelloOK, Sid: sid, ExpireAt: exp})
}

// onPair matches the client against the slot, creates the session with two
// fresh tickets (only hashes are stored), deletes the slot and delivers
// paired to both ends.
//
// A slot created from a hello with long=true gets a renewable lease
// (exp = now + LeaseSec, renewed on activity) and BOTH paired frames echo
// long=true; a short-lived slot keeps exp = now + ttl + grace untouched and
// echoes nothing (requirement 4.2 / 4.4).
func onPair(ctx context.Context, r *Router, c Caller, f wire.Frame) error {
	if f.V != wire.ProtocolVersion {
		return errf(wire.CodeBadVersion, "unsupported protocol version")
	}
	s := r.Store
	if err := checkIP(ctx, s, c.SourceIP, relay.RLKindPair, relay.IPMaxPairAttempts); err != nil {
		return err
	}
	pi, err := s.ClaimPair(ctx, f.PairHash)
	switch {
	case errors.Is(err, relay.ErrPairNotFound):
		return errf(wire.CodePairNotFound, "no such pair slot; code wrong or expired")
	case errors.Is(err, relay.ErrPairLocked):
		return errf(wire.CodePairLocked, "too many attempts on this code; restart the agent for a new code")
	case err != nil:
		return err
	}

	// v2 (§4.5): the sid was generated at hello time and stashed in the slot;
	// the Noise prologue on both ends already binds it.
	sid := pi.Sid
	tkAgent, err := newTicket()
	if err != nil {
		return err
	}
	tkClient, err := newTicket()
	if err != nil {
		return err
	}
	exp := time.Now().Unix() + r.SessionTTLSec + int64(relay.SessionGrace.Seconds())
	if pi.Long {
		exp = time.Now().Unix() + r.leaseSec()
	}
	si := relay.SessionItem{
		Sid:          sid,
		AgentConn:    pi.AgentConn,
		ClientConn:   c.ConnID,
		TkAgentHash:  ticketHash(tkAgent),
		TkClientHash: ticketHash(tkClient),
		State:        relay.StateActive,
		TTLSec:       r.SessionTTLSec,
		Exp:          exp,
		Long:         pi.Long,
	}
	if err := s.CreateSession(ctx, si); err != nil {
		return err
	}
	if err := s.DeletePair(ctx, f.PairHash); err != nil {
		return err
	}

	// paired to each side carries that side's own ticket; since v2 only the
	// client's paired carries pek = the stashed Noise msg1 (§4.5). The relay
	// never sees private keys, the pair code or any session key material.
	// long is echoed to BOTH ends: it is the effective mode, not the request.
	if err := postIgnoreGone(ctx, c.Poster, pi.AgentConn, wire.Frame{
		T: wire.TypePaired, Sid: sid, Ticket: tkAgent, Role: relay.RoleAgent, Long: pi.Long,
	}); err != nil {
		return err
	}
	if err := postIgnoreGone(ctx, c.Poster, c.ConnID, wire.Frame{
		T: wire.TypePaired, Sid: sid, Ticket: tkClient, PeerKey: pi.HSMsg1, Role: relay.RoleClient, Long: pi.Long,
	}); err != nil {
		return err
	}
	if err := s.AuthConn(ctx, pi.AgentConn, sid, relay.RoleAgent, exp); err != nil {
		return err
	}
	return s.AuthConn(ctx, c.ConnID, sid, relay.RoleClient, exp)
}

// onResume rebinds a connection to an existing session with a one-shot
// ticket, issues a fresh ticket, then replays the role's OUTBOX in order.
// For a long-lived session the resumed frame echoes long and the record's
// lease is refreshed (RebindConn renews it; AuthConn must use the same
// renewed horizon so the connection record outlives the resume).
func onResume(ctx context.Context, r *Router, c Caller, f wire.Frame) error {
	s := r.Store
	if f.V != wire.ProtocolVersion {
		return errf(wire.CodeBadVersion, "unsupported protocol version")
	}
	si, err := s.GetSession(ctx, f.Sid)
	if errors.Is(err, relay.ErrNoSession) {
		return errf(wire.CodeSessionNotFound, "session does not exist or has ended; pair again")
	}
	if err != nil {
		return err
	}
	h := ticketHash(f.Ticket)
	var role, oldHash string
	switch h {
	case si.TkAgentHash:
		role, oldHash = relay.RoleAgent, si.TkAgentHash
	case si.TkClientHash:
		role, oldHash = relay.RoleClient, si.TkClientHash
	default:
		// Wrong ticket: SESS# is left untouched.
		return errf(wire.CodeBadTicket, "ticket mismatch; pair again")
	}
	newTk, err := newTicket()
	if err != nil {
		return err
	}
	// A long session is re-leased by RebindConn; the connection record must
	// follow the same horizon. Short-lived sessions keep si.Exp unchanged.
	connExp := si.Exp
	if si.Long {
		connExp = time.Now().Unix() + r.leaseSec()
	}
	err = s.RebindConn(ctx, f.Sid, role, c.ConnID, oldHash, ticketHash(newTk))
	switch {
	case errors.Is(err, relay.ErrNoSession):
		return errf(wire.CodeSessionNotFound, "session does not exist or has ended; pair again")
	case errors.Is(err, relay.ErrBadTicket):
		return errf(wire.CodeBadTicket, "ticket already used; pair again")
	case err != nil:
		return err
	}
	if err := s.AuthConn(ctx, c.ConnID, f.Sid, role, connExp); err != nil {
		return err
	}
	if err := c.Poster.Post(ctx, c.ConnID, wire.Frame{T: wire.TypeResumed, Sid: f.Sid, Ticket: newTk, Long: si.Long}); err != nil {
		return err
	}
	// Replay stashed chunks in order, deleting exactly what was delivered.
	// Deletes are flushed every replayDeleteBatch chunks (and on stop), so
	// a partial PostToConnection failure leaves only the UNdelivered chunks
	// in the OUTBOX: a later resume retries them without re-delivering the
	// successful ones (task 18).
	frames, sks, err := s.Drain(ctx, f.Sid, role)
	if err != nil {
		return err
	}
	delivered := 0
	for _, of := range frames {
		if perr := c.Poster.Post(ctx, c.ConnID, of); perr != nil {
			break
		}
		delivered++
		if delivered == replayDeleteBatch {
			if derr := s.DeleteDrained(ctx, f.Sid, sks[:delivered]); derr != nil {
				return derr
			}
			sks = sks[delivered:]
			delivered = 0
		}
	}
	if delivered > 0 {
		return s.DeleteDrained(ctx, f.Sid, sks[:delivered])
	}
	return nil
}

// onData forwards a ciphertext chunk to the peer connection; if the peer is
// gone (GoneException or detached), the chunk is stashed in the OUTBOX.
func onData(ctx context.Context, s *relay.Store, c Caller, f wire.Frame) error {
	ci, err := s.GetConn(ctx, c.ConnID)
	if err != nil {
		if errors.Is(err, relay.ErrNoConn) {
			return errf(wire.CodeUnauthenticated, "connection unknown or expired")
		}
		return err
	}
	si, err := s.GetSession(ctx, ci.Sid)
	if errors.Is(err, relay.ErrNoSession) {
		return errf(wire.CodeSessionNotFound, "session does not exist or has ended")
	}
	if err != nil {
		return err
	}
	renewIfLong(ctx, s, c, si)
	peerConn := si.ClientConn
	peerRole := relay.RoleClient
	if ci.Role == relay.RoleClient {
		peerConn, peerRole = si.AgentConn, relay.RoleAgent
	}
	if peerConn == "" {
		return s.Enqueue(ctx, ci.Sid, peerRole, f)
	}
	err = c.Poster.Post(ctx, peerConn, f)
	if isGone(err) {
		return s.Enqueue(ctx, ci.Sid, peerRole, f)
	}
	return err
}

// onHS routes the live Noise handshake frames (design.md §4.5). Pending
// (agent-only by construction): hs{seq:1} is stashed into the pairing slot and
// rides along with paired. Authed: forward verbatim to the peer. hs is a live
// handshake frame and NEVER goes to the OUTBOX — resume rebinds tickets but
// never re-runs the handshake — so with no live peer it is dropped and logged;
// the endpoint's handshake timeout surfaces the failure.
func onHS(ctx context.Context, r *Router, c Caller, f wire.Frame) error {
	s := r.Store
	ci, err := s.GetConn(ctx, c.ConnID)
	if err != nil {
		if errors.Is(err, relay.ErrNoConn) {
			return errf(wire.CodeUnauthenticated, "connection unknown or expired")
		}
		return err
	}
	if ci.State == relay.ConnPending {
		if f.Seq != wire.HSMsg1 {
			return errf(wire.CodeUnauthenticated, "pending accepts only the agent's hs seq 1")
		}
		err := s.SetPairHS(ctx, ci.PairHash, f.Body)
		if errors.Is(err, relay.ErrPairNotFound) {
			return errf(wire.CodePairNotFound, "pair slot gone; hs msg1 not stashed")
		}
		return err
	}
	si, err := s.GetSession(ctx, ci.Sid)
	if errors.Is(err, relay.ErrNoSession) {
		return errf(wire.CodeSessionNotFound, "session does not exist or has ended")
	}
	if err != nil {
		return err
	}
	peerConn := si.ClientConn
	if ci.Role == relay.RoleClient {
		peerConn = si.AgentConn
	}
	if peerConn == "" {
		logJSON(map[string]any{"route": "hs", "conn": c.ConnID, "sid": ci.Sid, "seq": f.Seq, "action": "drop", "result": "peer_detached"})
		return nil
	}
	err = c.Poster.Post(ctx, peerConn, f)
	if isGone(err) {
		logJSON(map[string]any{"route": "hs", "conn": c.ConnID, "sid": ci.Sid, "seq": f.Seq, "action": "drop", "result": "peer_gone"})
		return nil
	}
	return err
}

// renewIfLong refreshes a long-lived session's lease on activity (data /
// ping). Renewal is throttled inside the store: the conditional write only
// lands once less than half the lease is left, so a busy session still costs
// at most one write per LeaseSec/2 (requirement 4.2 / 4.6). The calling
// connection record is renewed under the same throttle — otherwise a long
// session that never redials would lose its CONN# record after LeaseSec.
// Short-lived sessions are never touched: their exp stays the fixed
// ttl+grace value.
func renewIfLong(ctx context.Context, s *relay.Store, c Caller, si relay.SessionItem) {
	if !si.Long {
		return
	}
	exp := s.LeaseExpiry()
	if err := s.RenewSession(ctx, si.Sid, exp); err != nil {
		logJSON(map[string]any{
			"route": "$default", "conn": c.ConnID, "sid": si.Sid, "action": "renew", "result": "error",
		})
	}
	if err := s.RenewConn(ctx, c.ConnID, exp); err != nil {
		logJSON(map[string]any{
			"route": "$default", "conn": c.ConnID, "sid": si.Sid, "action": "renew_conn", "result": "error",
		})
	}
}

// onPing replies pong only while the caller's session still exists. For a
// long-lived session it also renews the lease; short-lived sessions keep their
// fixed expiry. A missing record is an explicit session_not_found, never a
// successful pong that would leave the endpoint looking paired.
func onPing(ctx context.Context, s *relay.Store, c Caller) error {
	ci, err := s.GetConn(ctx, c.ConnID)
	if err != nil {
		if errors.Is(err, relay.ErrNoConn) {
			return errf(wire.CodeUnauthenticated, "connection unknown or expired")
		}
		return err
	}
	if ci.Sid == "" {
		return errf(wire.CodeUnauthenticated, "connection is not paired")
	}
	si, err := s.GetSession(ctx, ci.Sid)
	if err != nil {
		if errors.Is(err, relay.ErrNoSession) {
			return errf(wire.CodeSessionNotFound, "session does not exist or has ended; pair again")
		}
		return err
	}
	renewIfLong(ctx, s, c, si)
	return c.Poster.Post(ctx, c.ConnID, wire.Frame{T: wire.TypePong, Sid: ci.Sid})
}

// onBye forwards the farewell to the peer and closes the session (record +
// all stashed chunks).
func onBye(ctx context.Context, s *relay.Store, c Caller, f wire.Frame) error {
	ci, err := s.GetConn(ctx, c.ConnID)
	if err != nil {
		if errors.Is(err, relay.ErrNoConn) {
			return errf(wire.CodeUnauthenticated, "connection unknown or expired")
		}
		return err
	}
	if ci.Sid == "" {
		// Never paired: there is no session to close, the connection is done.
		return s.DeleteConn(ctx, c.ConnID)
	}
	si, err := s.GetSession(ctx, ci.Sid)
	if err != nil && !errors.Is(err, relay.ErrNoSession) {
		return err
	}
	if err == nil {
		peerConn := si.ClientConn
		if ci.Role == relay.RoleClient {
			peerConn = si.AgentConn
		}
		if peerConn != "" {
			if perr := postIgnoreGone(ctx, c.Poster, peerConn, wire.Frame{T: wire.TypeBye, Sid: ci.Sid, Msg: f.Msg}); perr != nil {
				return perr
			}
		}
	}
	return s.CloseSession(ctx, ci.Sid)
}

func postIgnoreGone(ctx context.Context, p ConnectionPoster, connID string, f wire.Frame) error {
	err := p.Post(ctx, connID, f)
	if isGone(err) {
		return nil
	}
	return err
}

func isGone(err error) bool {
	var gone *types.GoneException
	return errors.As(err, &gone)
}

// newSid returns 16 random bytes as 32 hex chars.
func newSid() (string, error) {
	b := make([]byte, sidBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("handler: generate sid: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// newTicket generates ticketBytes random bytes in base64url form using the
// standard library only — the relay never imports internal/crypto.
func newTicket() (string, error) {
	b := make([]byte, ticketBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("handler: generate ticket: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ticketHash mirrors crypto.TicketHash: hex(SHA256("tether-ticket-v1|" + t)).
// Only the hash is ever persisted.
func ticketHash(t string) string {
	sum := sha256.Sum256([]byte("tether-ticket-v1|" + t))
	return hex.EncodeToString(sum[:])
}
