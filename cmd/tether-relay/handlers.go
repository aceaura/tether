package main

import (
	"crypto/subtle"
	"time"

	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// onHello is the agent side of the handshake (design.md §4.3, §8.4):
// version is already checked; rate-limit per IP, then conditionally create
// the pairing slot — an existing live slot yields pair_collision and is
// never overwritten (requirement 8.1c).
func (r *relay) onHello(c *conn, f wire.Frame) {
	if !r.helloAllowed(c.ip) {
		r.sendErr(c, wire.CodeRateLimited, "too many hello frames from this IP")
		return
	}
	now := r.now()
	r.mu.Lock()
	if old, ok := r.pairs[f.PairHash]; ok {
		if now.Before(old.exp) {
			r.mu.Unlock()
			r.sendErr(c, wire.CodePairCollision, "pair_hash already registered")
			return
		}
		delete(r.pairs, f.PairHash) // expired slot: sweep may not have run yet
	}
	ttlSec := f.TTLSec
	if ttlSec <= 0 {
		ttlSec = int64(defaultSessionTTL / time.Second)
	}
	pairTTL := r.cfg.pairCodeTTL
	if f.PTTLSec > 0 {
		req := time.Duration(f.PTTLSec) * time.Second
		if req < MinPairTTL {
			req = MinPairTTL
		}
		if req > MaxPairTTL {
			req = MaxPairTTL
		}
		pairTTL = req
	}
	slot := &pairSlot{
		agent:  c,
		sid:    newSID(), // v2: sid exists from hello on; the Noise prologue binds it
		ttlSec: ttlSec,
		exp:    now.Add(pairTTL),
		long:   f.Long, // requirement 4.2: the agent asks for a renewable lease
	}
	r.pairs[f.PairHash] = slot
	c.state = statePending
	c.pairHash = f.PairHash
	c.authExp = slot.exp // waiting for a peer is bounded by the pair code TTL
	r.mu.Unlock()

	_ = c.send(wire.Frame{T: wire.TypeHelloOK, Sid: slot.sid, PairHash: f.PairHash, ExpireAt: slot.exp.Unix()})
	r.log(map[string]any{"route": "hello", "conn": c.id, "action": "create_pair", "result": "ok", "exp": slot.exp.Unix()})
}

// onHS handles the live Noise handshake frames (design.md §4.5): while
// pending, the agent's hs{seq:1} is stashed in the pairing slot and rides
// along with paired; once authed, hs is forwarded verbatim. hs never goes to
// the outbox — resume rebinds tickets but never re-runs the handshake — so a
// frame with no live peer is dropped and logged.
func (r *relay) onHS(c *conn, f wire.Frame) {
	r.mu.Lock()
	if c.state == statePending {
		slot := r.pairs[c.pairHash]
		if slot == nil || slot.agent != c || f.Seq != wire.HSMsg1 {
			r.mu.Unlock()
			r.fail(c, wire.CodeUnauthenticated, "pending accepts only the agent's hs seq 1")
			return
		}
		slot.hsMsg1 = f.Body
		r.mu.Unlock()
		if r.verbose {
			r.log(map[string]any{"route": "hs", "conn": c.id, "sid": f.Sid, "seq": f.Seq, "action": "stash", "result": "ok"})
		}
		return
	}
	if f.Sid != c.sid {
		r.mu.Unlock()
		r.sendErr(c, wire.CodeSessionNotFound, "hs sid does not match connection session")
		return
	}
	s := r.sessions[c.sid]
	if s == nil {
		r.mu.Unlock()
		r.sendErr(c, wire.CodeSessionNotFound, "no such session")
		return
	}
	peerRole := "agent"
	if c.role == "agent" {
		peerRole = "client"
	}
	peer := s.connFor(peerRole)
	if peer == nil || peer.dead {
		r.mu.Unlock()
		r.log(map[string]any{"route": "hs", "conn": c.id, "sid": c.sid, "seq": f.Seq, "action": "drop", "result": "peer_detached"})
		return
	}
	r.mu.Unlock()

	if err := peer.send(f); err != nil {
		// Live handshake frame: no outbox fallback, the peer is simply gone.
		peer.close(websocket.StatusNormalClosure, "write failed")
		return
	}
	if r.verbose {
		r.log(map[string]any{"route": "hs", "conn": c.id, "sid": c.sid, "seq": f.Seq, "size": len(f.Body), "action": "forward", "result": "ok"})
	}
}

// onPair matches a client against a pairing slot. ClaimPair semantics:
// attempts is incremented on every claim; exceeding PairMaxAttempts locks
// the slot. Failed attempts also count against the source IP budget.
func (r *relay) onPair(c *conn, f wire.Frame) {
	if r.pairLimited(c.ip) {
		r.sendErr(c, wire.CodeRateLimited, "too many failed pair attempts from this IP")
		return
	}
	now := r.now()
	r.mu.Lock()
	slot, ok := r.pairs[f.PairHash]
	if !ok || !now.Before(slot.exp) {
		if ok {
			delete(r.pairs, f.PairHash)
		}
		r.mu.Unlock()
		r.pairFailed(c.ip)
		r.sendErr(c, wire.CodePairNotFound, "no such pairing slot")
		return
	}
	slot.attempts++
	if slot.attempts > r.cfg.pairMaxAttempts {
		r.mu.Unlock()
		r.pairFailed(c.ip)
		r.sendErr(c, wire.CodePairLocked, "pairing slot locked after too many attempts")
		return
	}
	agent := slot.agent
	if agent.dead {
		// Slot survives until TTL, but the agent is unreachable: the claim
		// fails and burns one attempt, exactly like a failed claim.
		r.mu.Unlock()
		r.pairFailed(c.ip)
		r.sendErr(c, wire.CodePeerGone, "agent connection is gone")
		return
	}

	sid := slot.sid // v2: sid was generated at hello; both Noise prologues bind it
	tkAgent, tkClient := newTicket(), newTicket()
	ttl := time.Duration(slot.ttlSec) * time.Second
	exp := now.Add(ttl + r.cfg.sessionGrace)
	if slot.long {
		// Long session: exp is a lease renewed by activity, not the fixed
		// ttl+grace deadline (requirement 4.2). Short-lived sessions keep
		// exp = now + ttl + grace byte for byte.
		exp = now.Add(r.cfg.leaseSec)
	}
	s := &session{
		sid:          sid,
		agent:        agent,
		client:       c,
		tkAgentHash:  ticketHash(tkAgent),
		tkClientHash: ticketHash(tkClient),
		created:      now,
		exp:          exp,
		outbox:       make(map[string][]outboxItem),
		long:         slot.long,
	}
	s.refreshState()
	r.sessions[sid] = s
	delete(r.pairs, f.PairHash) // matching consumes the slot: the code is one-shot

	agent.state = stateAuthed
	agent.sid = sid
	agent.role = "agent"
	agent.pairHash = ""
	agent.authExp = s.exp
	c.state = stateAuthed
	c.sid = sid
	c.role = "client"
	c.authExp = s.exp
	hsMsg1 := slot.hsMsg1
	// Hold the client's write lock before the session becomes visible: a
	// racing hs{seq:1} forwarded by onHS must queue behind the client's paired.
	// Safe under r.mu because send never takes r.mu, and this conn is fresh.
	c.wmu.Lock()
	r.mu.Unlock()

	// v2 (§4.5): only the client's paired carries pek = the stashed Noise
	// msg1 (empty if hs{seq:1} raced the match; onHS then forwards it live).
	// Long is echoed to both ends so they know which mode actually took
	// effect (requirement 4.1); false is omitted by the encoder.
	_ = agent.send(wire.Frame{T: wire.TypePaired, Sid: sid, Ticket: tkAgent, Role: "agent", Long: s.long, ExpireAt: s.exp.Unix()})
	_ = c.sendLocked(wire.Frame{T: wire.TypePaired, Sid: sid, Ticket: tkClient, PeerKey: hsMsg1, Role: "client", Long: s.long, ExpireAt: s.exp.Unix()})
	c.wmu.Unlock()
	fields := map[string]any{"route": "pair", "conn": c.id, "sid": sid, "action": "match", "result": "ok"}
	if s.long {
		fields["long"] = true
	}
	r.log(fields)
}

// onResume rebinds a connection with a one-time ticket: verify the hash,
// rotate the ticket, reply resumed, then redeliver the outbox in order.
// Tickets only rebind connections; they never rebuild the crypto session.
func (r *relay) onResume(c *conn, f wire.Frame) {
	now := r.now()
	r.mu.Lock()
	s, ok := r.sessions[f.Sid]
	// A long session is not rejected on its lease deadline: the record is
	// reclaimed only after both roles stayed detached past detachedGrace,
	// and a resume is exactly the activity that renews it (requirement 4.2).
	// Short-lived sessions keep the fixed-exp rejection unchanged.
	if !ok || (!s.long && !now.Before(s.exp)) {
		r.mu.Unlock()
		r.sendErr(c, wire.CodeSessionNotFound, "no such session")
		return
	}
	h := ticketHash(f.Ticket)
	var role string
	switch {
	case subtle.ConstantTimeCompare([]byte(h), []byte(s.tkAgentHash)) == 1:
		role = "agent"
	case subtle.ConstantTimeCompare([]byte(h), []byte(s.tkClientHash)) == 1:
		role = "client"
	default:
		r.mu.Unlock()
		r.sendErr(c, wire.CodeBadTicket, "ticket verification failed")
		return
	}
	newTk := newTicket()
	if role == "agent" {
		s.tkAgentHash = ticketHash(newTk)
	} else {
		s.tkClientHash = ticketHash(newTk)
	}
	old := s.connFor(role)
	s.setConn(role, c, now) // clears this role's detach clock
	r.renewLocked(s, now)   // long sessions: resume is activity
	c.state = stateAuthed
	c.sid = s.sid
	c.role = role
	c.authExp = s.exp
	exp := s.exp
	long := s.long
	drained := s.drainOutbox(role)
	r.mu.Unlock()

	if old != nil && old != c && !old.dead {
		old.close(websocket.StatusNormalClosure, "connection rebound")
	}
	// Long is echoed so both ends know the mode that actually took effect
	// (requirement 4.1); false is omitted by the encoder.
	_ = c.send(wire.Frame{T: wire.TypeResumed, Sid: s.sid, Ticket: newTk, Role: role, Long: long, ExpireAt: exp.Unix()})
	for _, fr := range drained {
		if err := c.send(fr); err != nil {
			break
		}
	}
	fields := map[string]any{"route": "resume", "conn": c.id, "sid": s.sid, "role": role, "action": "rebind", "result": "ok", "redelivered": len(drained)}
	if long {
		fields["long"] = true
	}
	r.log(fields)
}

// onData forwards a ciphertext chunk to the peer verbatim; if the peer is
// detached the frame is buffered in the session outbox for resume redelivery.
func (r *relay) onData(c *conn, f wire.Frame) {
	r.mu.Lock()
	if f.Sid != c.sid {
		r.mu.Unlock()
		r.sendErr(c, wire.CodeSessionNotFound, "data sid does not match connection session")
		return
	}
	s := r.sessions[c.sid]
	if s == nil {
		r.mu.Unlock()
		r.sendErr(c, wire.CodeSessionNotFound, "no such session")
		return
	}
	r.renewLocked(s, r.now()) // data is activity: renew a long session's lease
	peerRole := "agent"
	if c.role == "agent" {
		peerRole = "client"
	}
	peer := s.connFor(peerRole)
	if peer == nil || peer.dead {
		if s.outboxCount() >= r.cfg.outboxMaxItems {
			r.mu.Unlock()
			r.sendErr(c, wire.CodeInternal, "outbox full")
			r.log(map[string]any{"route": "data", "conn": c.id, "sid": c.sid, "mid": f.MsgID, "seq": f.Seq, "action": "buffer", "result": "outbox_full"})
			return
		}
		now := r.now()
		s.outbox[peerRole] = append(s.outbox[peerRole], outboxItem{frame: f, ts: now, exp: now.Add(r.cfg.outboxTTL)})
		r.mu.Unlock()
		if r.verbose {
			r.log(map[string]any{"route": "data", "conn": c.id, "sid": c.sid, "mid": f.MsgID, "seq": f.Seq, "size": len(f.Body), "action": "buffer", "result": "ok"})
		}
		return
	}
	r.mu.Unlock()

	if err := peer.send(f); err != nil {
		// Peer died mid-write: fall back to buffering so resume can redeliver.
		r.mu.Lock()
		if s2 := r.sessions[c.sid]; s2 != nil && s2.outboxCount() < r.cfg.outboxMaxItems {
			now := r.now()
			s2.outbox[peerRole] = append(s2.outbox[peerRole], outboxItem{frame: f, ts: now, exp: now.Add(r.cfg.outboxTTL)})
		}
		r.mu.Unlock()
		peer.close(websocket.StatusNormalClosure, "write failed")
		return
	}
	if r.verbose {
		r.log(map[string]any{"route": "data", "conn": c.id, "sid": c.sid, "mid": f.MsgID, "seq": f.Seq, "size": len(f.Body), "action": "forward", "result": "ok"})
	}
}

// onPing answers pong only while the caller's session still exists. This makes
// the periodic keepalive a session existence check as well as a connection
// keepalive; a missing record must not leave either endpoint looking paired.
func (r *relay) onPing(c *conn) {
	r.mu.Lock()
	now := r.now()
	s := r.sessions[c.sid]
	if s == nil || (!s.long && !now.Before(s.exp)) {
		r.mu.Unlock()
		r.sendErr(c, wire.CodeSessionNotFound, "no such session")
		return
	}
	r.renewLocked(s, now)
	r.mu.Unlock()
	_ = c.send(wire.Frame{T: wire.TypePong, Sid: c.sid})
	if r.verbose {
		r.log(map[string]any{"route": "ping", "conn": c.id, "sid": c.sid, "action": "pong", "result": "ok"})
	}
}

// onBye forwards the bye to the peer and closes the session, dropping its
// outbox. A pending agent's bye simply releases its pairing slot.
func (r *relay) onBye(c *conn, f wire.Frame) {
	r.mu.Lock()
	if c.state == statePending {
		if slot := r.pairs[c.pairHash]; slot != nil && slot.agent == c {
			delete(r.pairs, c.pairHash)
		}
		r.mu.Unlock()
		r.log(map[string]any{"route": "bye", "conn": c.id, "action": "cancel_pair", "result": "ok"})
		c.close(websocket.StatusNormalClosure, "bye")
		return
	}
	s := r.sessions[c.sid]
	var peer *conn
	if s != nil {
		peer = s.connFor("agent")
		if c.role == "agent" {
			peer = s.connFor("client")
		}
		delete(r.sessions, c.sid) // CloseSession: session + all outbox items
	}
	r.mu.Unlock()

	if peer != nil && !peer.dead {
		_ = peer.send(wire.Frame{T: wire.TypeBye, Sid: c.sid, Msg: f.Msg})
		peer.close(websocket.StatusNormalClosure, "bye")
	}
	r.log(map[string]any{"route": "bye", "conn": c.id, "sid": c.sid, "action": "close_session", "result": "ok"})
	c.close(websocket.StatusNormalClosure, "bye")
}
