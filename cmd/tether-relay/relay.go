package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// Constants from the relay.* rows of the contract table in requirements.md.
// PairCodeTTL / TicketBytes mirror crypto.PairCodeTTL / crypto.TicketBytes;
// they are redefined here because the relay must not import internal/crypto.
const (
	ConnAuthWindow    = 10 * time.Second
	PairMaxAttempts   = 5
	IPMaxPairAttempts = 10
	IPRateWindow      = 10 * time.Minute
	OutboxTTL         = 15 * time.Minute
	OutboxMaxItems    = 2048
	SessionGrace      = 10 * time.Minute
	HelloMaxPerIP     = 20
	PairCodeTTL       = 5 * time.Minute
	// MinPairTTL / MaxPairTTL bound an agent-requested pair-code validity
	// (hello.pttl). The floor keeps code rotation clear of the per-IP hello
	// budget; the ceiling keeps a pending slot inside the idle window.
	MinPairTTL = time.Minute
	MaxPairTTL = 30 * time.Minute
	TicketBytes       = 32
	defaultSessionTTL = 2 * time.Hour // agent.DefaultTTL when hello omits ttl
	writeTimeout      = 5 * time.Second
	sweepInterval     = time.Second
)

// config carries the tunables so tests can shrink TTLs; production always
// uses defaultConfig() with the contract values above.
type config struct {
	connAuthWindow    time.Duration
	pairCodeTTL       time.Duration
	ipRateWindow      time.Duration
	outboxTTL         time.Duration
	sessionGrace      time.Duration
	pairMaxAttempts   int
	ipMaxPairAttempts int
	helloMaxPerIP     int
	outboxMaxItems    int
	sweepInterval     time.Duration
}

func defaultConfig() config {
	return config{
		connAuthWindow:    ConnAuthWindow,
		pairCodeTTL:       PairCodeTTL,
		ipRateWindow:      IPRateWindow,
		outboxTTL:         OutboxTTL,
		sessionGrace:      SessionGrace,
		pairMaxAttempts:   PairMaxAttempts,
		ipMaxPairAttempts: IPMaxPairAttempts,
		helloMaxPerIP:     HelloMaxPerIP,
		outboxMaxItems:    OutboxMaxItems,
		sweepInterval:     sweepInterval,
	}
}

type connState int

const (
	stateNew     connState = iota // allows: hello | pair | resume
	statePending                  // allows: hs (agent msg1) | ping | bye (agent waiting for a peer)
	stateAuthed                   // allows: data | hs | ping | bye | err
)

func (s connState) String() string {
	switch s {
	case stateNew:
		return "new"
	case statePending:
		return "pending"
	case stateAuthed:
		return "authed"
	}
	return "unknown"
}

// conn is one WebSocket connection. All mutable fields except the write
// mutex are guarded by relay.mu; dead is set exactly once by disconnect.
type conn struct {
	id   string
	ws   *websocket.Conn
	ip   string
	r    *relay
	wmu  sync.Mutex // serializes WebSocket writes
	dead bool

	state    connState
	sid      string
	role     string // "agent" | "client" once authed
	pairHash string // while pending
	authExp  time.Time
}

// pairSlot is the in-memory PAIR#<pair_hash> item (design.md §8.2). Since v2
// the sid is generated at hello time (the Noise prologue binds it) and hsMsg1
// holds the agent's stashed Noise msg1; no public key is stored anymore.
type pairSlot struct {
	agent    *conn
	sid      string
	hsMsg1   string
	ttlSec   int64
	attempts int
	exp      time.Time
}

type outboxItem struct {
	frame wire.Frame
	ts    time.Time
	exp   time.Time
}

// session is the in-memory SESS#<sid> item. outbox is keyed by recipient
// role; items are appended in arrival order and drained in ts/mid/seq order,
// mirroring the OUTBOX# sort key of the DynamoDB design.
type session struct {
	sid          string
	agent        *conn
	client       *conn
	tkAgentHash  string
	tkClientHash string
	state        string // active | agent_detached | client_detached
	created      time.Time
	exp          time.Time
	outbox       map[string][]outboxItem
}

func (s *session) connFor(role string) *conn {
	if role == "agent" {
		return s.agent
	}
	return s.client
}

func (s *session) setConn(role string, c *conn) {
	if role == "agent" {
		s.agent = c
	} else {
		s.client = c
	}
	s.refreshState()
}

func (s *session) refreshState() {
	switch {
	case s.agent != nil && s.client != nil:
		s.state = "active"
	case s.agent == nil:
		s.state = "agent_detached"
	default:
		s.state = "client_detached"
	}
}

func (s *session) outboxCount() int {
	n := 0
	for _, items := range s.outbox {
		n += len(items)
	}
	return n
}

type rlKey struct {
	ip   string
	kind string // "hello" | "pair"
}

type rlEntry struct {
	count int
	exp   time.Time
}

// relay is the whole server state: pairing slots, sessions, connections and
// per-IP rate counters, all in memory with exact TTL enforcement.
type relay struct {
	cfg     config
	verbose bool
	now     func() time.Time

	logw  io.Writer
	logMu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	pairs    map[string]*pairSlot
	sessions map[string]*session
	conns    map[*conn]struct{}
	rl       map[rlKey]*rlEntry
}

func newRelay(cfg config, logw io.Writer, verbose bool) *relay {
	ctx, cancel := context.WithCancel(context.Background())
	r := &relay{
		cfg:      cfg,
		verbose:  verbose,
		now:      time.Now,
		logw:     logw,
		ctx:      ctx,
		cancel:   cancel,
		pairs:    make(map[string]*pairSlot),
		sessions: make(map[string]*session),
		conns:    make(map[*conn]struct{}),
		rl:       make(map[rlKey]*rlEntry),
	}
	go r.sweepLoop()
	return r
}

// handleWS upgrades one HTTP request and runs its read loop to completion.
func (r *relay) handleWS(w http.ResponseWriter, req *http.Request) {
	ws, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(wire.MaxFrameBytes) // oversized frame → close 1009, like API Gateway
	ip := req.RemoteAddr
	if host, _, err := net.SplitHostPort(req.RemoteAddr); err == nil {
		ip = host
	}
	r.serve(ws, ip)
}

func (r *relay) serve(ws *websocket.Conn, ip string) {
	c := &conn{
		id:      randHex(8),
		ws:      ws,
		ip:      ip,
		r:       r,
		state:   stateNew,
		authExp: r.now().Add(r.cfg.connAuthWindow),
	}
	r.mu.Lock()
	r.conns[c] = struct{}{}
	r.mu.Unlock()
	r.log(map[string]any{"route": "connect", "conn": c.id, "ip": ip, "action": "accept", "result": "ok"})

	defer func() {
		r.disconnect(c)
		_ = ws.CloseNow()
	}()
	for {
		_, b, err := ws.Read(r.ctx)
		if err != nil {
			return
		}
		r.handleFrame(c, b)
		r.mu.Lock()
		dead := c.dead
		r.mu.Unlock()
		if dead {
			return
		}
	}
}

// disconnect is the $disconnect equivalent: clear the connection, mark its
// session side detached (keeping SESS# for resume). Idempotent.
func (r *relay) disconnect(c *conn) {
	r.mu.Lock()
	if c.dead {
		r.mu.Unlock()
		return
	}
	c.dead = true
	delete(r.conns, c)
	sid, role, st := c.sid, c.role, c.state
	if st == stateAuthed {
		if s := r.sessions[c.sid]; s != nil && s.connFor(c.role) == c {
			s.setConn(c.role, nil)
		}
	}
	r.mu.Unlock()
	r.log(map[string]any{"route": "disconnect", "conn": c.id, "sid": sid, "role": role, "action": "detach", "result": "ok"})
}

// handleFrame parses one inbound message and dispatches it through the
// connection state machine (design.md §3.2).
func (r *relay) handleFrame(c *conn, b []byte) {
	var f wire.Frame
	if err := json.Unmarshal(b, &f); err != nil {
		r.fail(c, wire.CodeInternal, "malformed frame")
		return
	}
	// Version is checked before Validate so the peer gets bad_version, not a
	// generic validation error.
	switch f.T {
	case wire.TypeHello, wire.TypePair, wire.TypeResume:
		if f.V != wire.ProtocolVersion {
			r.fail(c, wire.CodeBadVersion, "unsupported protocol version")
			return
		}
	}
	if err := f.Validate(); err != nil {
		r.fail(c, wire.CodeInternal, err.Error())
		return
	}

	r.mu.Lock()
	st := c.state
	expired := r.now().After(c.authExp)
	r.mu.Unlock()
	if expired {
		if st == stateAuthed {
			r.fail(c, wire.CodeSessionNotFound, "session expired")
		} else {
			r.fail(c, wire.CodeUnauthenticated, "auth window expired")
		}
		return
	}
	if !frameAllowed(st, f.T) {
		r.fail(c, wire.CodeUnauthenticated, "frame not allowed in state "+st.String())
		return
	}

	switch f.T {
	case wire.TypeHello:
		r.onHello(c, f)
	case wire.TypePair:
		r.onPair(c, f)
	case wire.TypeResume:
		r.onResume(c, f)
	case wire.TypeHS:
		r.onHS(c, f)
	case wire.TypeData:
		r.onData(c, f)
	case wire.TypeErr:
		// Endpoint feedback (e.g. reassembly_failed, requirement 3A.2):
		// forward to the peer exactly like data (design §3.2).
		r.onData(c, f)
	case wire.TypePing:
		r.onPing(c)
	case wire.TypeBye:
		r.onBye(c, f)
	}
}

func frameAllowed(st connState, t wire.Type) bool {
	switch st {
	case stateNew:
		return t == wire.TypeHello || t == wire.TypePair || t == wire.TypeResume
	case statePending:
		// hs is agent-only by construction: pending is reached via hello.
		return t == wire.TypeHS || t == wire.TypePing || t == wire.TypeBye
	case stateAuthed:
		return t == wire.TypeData || t == wire.TypeHS || t == wire.TypePing || t == wire.TypeBye || t == wire.TypeErr
	}
	return false
}

// send writes one frame; the per-conn mutex keeps a single concurrent writer.
func (c *conn) send(f wire.Frame) error {
	b, err := wire.Encode(f)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.writeFrame(b)
}

// sendLocked is send for callers already holding c.wmu.
func (c *conn) sendLocked(f wire.Frame) error {
	b, err := wire.Encode(f)
	if err != nil {
		return err
	}
	return c.writeFrame(b)
}

func (c *conn) writeFrame(b []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, b)
}

// close terminates the connection. CloseNow is used instead of Close because
// the close handshake would block on readMu held by the peer's own blocked
// Read when invoked from a foreign goroutine. Any err/bye frame is written
// before close, so the peer still receives it (TCP delivers buffered data).
func (c *conn) close(code websocket.StatusCode, reason string) {
	_ = c.ws.CloseNow()
}

// sendErr posts an err frame without closing the connection (business error).
func (r *relay) sendErr(c *conn, code, msg string) {
	_ = c.send(wire.Frame{T: wire.TypeErr, Sid: c.sid, Code: code, Msg: msg})
	r.log(map[string]any{"route": "err", "conn": c.id, "sid": c.sid, "action": code, "result": "err"})
}

// fail posts an err frame and closes the connection (protocol violation).
func (r *relay) fail(c *conn, code, msg string) {
	r.sendErr(c, code, msg)
	c.close(websocket.StatusPolicyViolation, code)
}

// sweepLoop enforces memory TTLs exactly (no DynamoDB-style eventual delay).
func (r *relay) sweepLoop() {
	t := time.NewTicker(r.cfg.sweepInterval)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
			r.sweep()
		}
	}
}

func (r *relay) sweep() {
	now := r.now()
	var closing []*conn
	var expired []*session

	r.mu.Lock()
	for ph, slot := range r.pairs {
		if !now.Before(slot.exp) {
			delete(r.pairs, ph)
			if a := slot.agent; a != nil && !a.dead && a.state == statePending && a.pairHash == ph {
				closing = append(closing, a)
			}
		}
	}
	for sid, s := range r.sessions {
		if !now.Before(s.exp) {
			delete(r.sessions, sid)
			expired = append(expired, s)
			continue
		}
		for role, items := range s.outbox {
			kept := items[:0]
			for _, it := range items {
				if now.Before(it.exp) {
					kept = append(kept, it)
				}
			}
			if len(kept) == 0 {
				delete(s.outbox, role)
			} else {
				s.outbox[role] = kept
			}
		}
	}
	for c := range r.conns {
		if c.state != stateAuthed && !now.Before(c.authExp) {
			closing = append(closing, c)
		}
	}
	for k, e := range r.rl {
		if !now.Before(e.exp) {
			delete(r.rl, k)
		}
	}
	r.mu.Unlock()

	for _, s := range expired {
		for _, c := range []*conn{s.agent, s.client} {
			if c != nil && !c.dead {
				_ = c.send(wire.Frame{T: wire.TypeBye, Sid: s.sid, Msg: "session expired"})
				closing = append(closing, c)
			}
		}
		r.log(map[string]any{"route": "sweep", "sid": s.sid, "action": "expire_session", "result": "ok"})
	}
	for _, c := range closing {
		c.close(websocket.StatusNormalClosure, "expired")
	}
}

// shutdown cancels the lifecycle context and closes every live connection.
func (r *relay) shutdown() {
	r.cancel()
	r.mu.Lock()
	conns := make([]*conn, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	for _, c := range conns {
		c.close(websocket.StatusGoingAway, "relay shutting down")
	}
}

// helloAllowed counts every hello per IP window (HelloMaxPerIP).
func (r *relay) helloAllowed(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := rlKey{ip, "hello"}
	e := r.rl[k]
	now := r.now()
	if e == nil || !now.Before(e.exp) {
		e = &rlEntry{exp: now.Add(r.cfg.ipRateWindow)}
		r.rl[k] = e
	}
	e.count++
	return e.count <= r.cfg.helloMaxPerIP
}

// pairLimited reports whether the IP already burned its failed-pair budget.
func (r *relay) pairLimited(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.rl[rlKey{ip, "pair"}]
	return e != nil && r.now().Before(e.exp) && e.count >= r.cfg.ipMaxPairAttempts
}

// pairFailed records one failed pair attempt against the source IP.
func (r *relay) pairFailed(ip string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := rlKey{ip, "pair"}
	e := r.rl[k]
	now := r.now()
	if e == nil || !now.Before(e.exp) {
		e = &rlEntry{exp: now.Add(r.cfg.ipRateWindow)}
		r.rl[k] = e
	}
	e.count++
}

// log writes one single-line JSON record. It never includes frame Body
// (requirement 8.10); data frames log mid/seq/size only.
func (r *relay) log(fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["ts"] = r.now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(fields)
	if err != nil {
		return
	}
	r.logMu.Lock()
	defer r.logMu.Unlock()
	fmt.Fprintln(r.logw, string(b))
}

// newTicket mirrors crypto.NewTicket: TicketBytes random bytes, base64url.
// Implemented locally because the relay must not import internal/crypto.
func newTicket() string {
	b := make([]byte, TicketBytes)
	if _, err := rand.Read(b); err != nil {
		panic("tether-relay: crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ticketHash mirrors crypto.TicketHash: hex(SHA256("tether-ticket-v1|" + t)).
func ticketHash(t string) string {
	sum := sha256.Sum256([]byte("tether-ticket-v1|" + t))
	return hex.EncodeToString(sum[:])
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("tether-relay: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func newSID() string { return randHex(16) }

// drainOutbox removes and returns the role's buffered frames in delivery
// order (ts, then mid, then seq — the OUTBOX# sort-key semantics).
func (s *session) drainOutbox(role string) []wire.Frame {
	items := s.outbox[role]
	delete(s.outbox, role)
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if !a.ts.Equal(b.ts) {
			return a.ts.Before(b.ts)
		}
		if a.frame.MsgID != b.frame.MsgID {
			return a.frame.MsgID < b.frame.MsgID
		}
		return a.frame.Seq < b.frame.Seq
	})
	frames := make([]wire.Frame, 0, len(items))
	for _, it := range items {
		frames = append(frames, it.frame)
	}
	return frames
}
