// Package stub provides an in-process WebSocket relay that speaks exactly the
// same line protocol and connection state machine as relay-lambda
// (design.md §3.2 and §8), so integration tests run without AWS credentials
// or network access (requirement 14.1). State is kept in memory only.
package stub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// Mirrors of the relay.* contract constants (requirements.md constant table).
// The stub keeps local copies so it never links relay-lambda or its AWS
// dependencies. IP-dimension rate limiting and the ConnAuthWindow timer are
// intentionally not modeled: every test connection comes from loopback and
// the state machine below already enforces authentication before data.
const (
	pairMaxAttempts = 5                // relay.PairMaxAttempts
	outboxMaxItems  = 2048             // relay.OutboxMaxItems
	outboxTTL       = 15 * time.Minute // relay.OutboxTTL
	writeTimeout    = 2 * time.Second
)

// Relay is a loopback WebSocket relay. Create it with NewRelay; it shuts down
// automatically via t.Cleanup.
type Relay struct {
	t   testing.TB
	srv *httptest.Server

	mu         sync.Mutex
	pairs      map[string]*pairSlot
	sessions   map[string]*session
	conns      map[*conn]struct{}
	drop       int
	reorder    bool
	reorderBuf map[string][]wire.Frame
	dataFrames int64
	mids       map[string]struct{}
	byes       int64
}

type pairSlot struct {
	agent    *conn
	sid      string // generated at hello (v2): Noise prologue binds it
	hsMsg1   string // base64(Noise msg1) stashed from the pending agent's hs{seq:1}
	attempts int
	exp      time.Time
}

type outboxItem struct {
	f  wire.Frame
	at time.Time
}

type session struct {
	sid     string
	conns   map[string]*conn        // role → live conn, nil when detached
	tickets map[string]string       // role → current ticket hash (one-time)
	outbox  map[string][]outboxItem // role → frames destined for that role
}

type conn struct {
	r     *Relay
	ws    *websocket.Conn
	wmu   sync.Mutex
	state string // new | pending | authed (design.md §3.2)
	sid   string
	role  string
	ph    string
	dead  bool
}

// NewRelay starts an in-process WebSocket relay speaking the relay-lambda
// line protocol; it is closed automatically when the test ends.
func NewRelay(t testing.TB) *Relay {
	t.Helper()
	r := &Relay{
		t:          t,
		pairs:      make(map[string]*pairSlot),
		sessions:   make(map[string]*session),
		conns:      make(map[*conn]struct{}),
		reorderBuf: make(map[string][]wire.Frame),
		mids:       make(map[string]struct{}),
	}
	r.srv = httptest.NewServer(http.HandlerFunc(r.handle))
	t.Cleanup(func() {
		r.mu.Lock()
		for c := range r.conns {
			c.ws.CloseNow()
		}
		r.mu.Unlock()
		r.srv.Close()
	})
	return r
}

// URL returns ws://127.0.0.1:<port> for both ends to connect.
func (r *Relay) URL() string {
	return strings.Replace(r.srv.URL, "http://", "ws://", 1)
}

// DropNext deliberately drops the next n data frames (for reassembly-timeout
// and outbox tests).
func (r *Relay) DropNext(n int) {
	r.mu.Lock()
	r.drop = n
	r.mu.Unlock()
}

// KillConn forcibly disconnects every live connection of the given role
// ("agent" or "client"), detaching it from its session so subsequent data
// frames go to the outbox (for resume tests).
func (r *Relay) KillConn(role string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.conns {
		if c.role != role || c.state != "authed" {
			continue
		}
		if s := r.sessions[c.sid]; s != nil && s.conns[role] == c {
			s.conns[role] = nil
		}
		c.dead = true
		c.ws.CloseNow()
	}
}

// Reorder shuffles forwarding order of multi-chunk messages (for out-of-order
// reassembly tests, requirement 3A.6). Chunks of one MsgID are buffered until
// the Last frame arrives, then forwarded in reverse order — a deterministic
// shuffle that guarantees out-of-order arrival.
func (r *Relay) Reorder(on bool) {
	r.mu.Lock()
	r.reorder = on
	if !on {
		r.reorderBuf = make(map[string][]wire.Frame)
	}
	r.mu.Unlock()
}

// FramesSeen reports how many data frames the relay has received (including
// ones later dropped via DropNext). Test observation for chunking assertions.
func (r *Relay) FramesSeen() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dataFrames
}

// MsgCount reports how many distinct logical messages (MsgIDs) were seen.
func (r *Relay) MsgCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.mids)
}

// ByesSeen reports how many bye frames the relay has received.
func (r *Relay) ByesSeen() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byes
}

// PendingPairs reports how many pairing slots are currently registered
// (hello received, pair not yet matched). Lets tests sequence Hello before
// Pair without sleeps.
func (r *Relay) PendingPairs() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pairs)
}

func (r *Relay) handle(w http.ResponseWriter, req *http.Request) {
	ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ws.SetReadLimit(wire.MaxFrameBytes)
	c := &conn{r: r, ws: ws, state: "new"}
	r.mu.Lock()
	r.conns[c] = struct{}{}
	r.mu.Unlock()
	defer r.removeConn(c)

	ctx := req.Context()
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		f, err := wire.Decode(b)
		r.mu.Lock()
		if err != nil {
			c.send(errFrame(wire.CodeInternal, err.Error()))
			r.mu.Unlock()
			continue
		}
		r.dispatch(c, f)
		dead := c.dead
		r.mu.Unlock()
		if dead {
			return
		}
	}
}

func (r *Relay) removeConn(c *conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.conns, c)
	c.dead = true
	if c.state == "authed" {
		if s := r.sessions[c.sid]; s != nil && s.conns[c.role] == c {
			s.conns[c.role] = nil // detached; SESS kept for resume
		}
	}
	if c.state == "pending" {
		if p := r.pairs[c.ph]; p != nil && p.agent == c {
			delete(r.pairs, c.ph)
		}
	}
	c.ws.CloseNow()
}

// allowed implements the design.md §3.2 state machine: the accepted frame
// set tightens per state (requirement 8.8). Since v2, pending additionally
// accepts hs (agent-only by construction: pending is reached via hello) and
// authed accepts hs for the live Noise exchange (§4.5).
func allowed(state string, t wire.Type) bool {
	switch state {
	case "new":
		return t == wire.TypeHello || t == wire.TypePair || t == wire.TypeResume
	case "pending":
		return t == wire.TypeHS || t == wire.TypePing || t == wire.TypeBye
	case "authed":
		return t == wire.TypeData || t == wire.TypeHS || t == wire.TypePing || t == wire.TypeBye || t == wire.TypeErr
	}
	return false
}

// dispatch runs with r.mu held.
func (r *Relay) dispatch(c *conn, f wire.Frame) {
	if !allowed(c.state, f.T) {
		c.send(errFrame(wire.CodeUnauthenticated,
			fmt.Sprintf("frame %q not allowed in state %q", f.T, c.state)))
		c.dead = true
		c.ws.CloseNow()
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
	case wire.TypePing:
		c.send(wire.Frame{T: wire.TypePong})
	case wire.TypeBye:
		r.onBye(c, f)
	case wire.TypeErr:
		// Endpoint-originated err (e.g. reassembly_failed): relay to peer.
		r.forward(c, f)
	}
}

func (r *Relay) onHello(c *conn, f wire.Frame) {
	if _, exists := r.pairs[f.PairHash]; exists {
		// Conditional write attribute_not_exists(pk) (requirement 8.1c).
		c.send(errFrame(wire.CodePairCollision, "pair hash already registered"))
		return
	}
	p := &pairSlot{agent: c, sid: newID(), exp: time.Now().Add(crypto.PairCodeTTL)}
	r.pairs[f.PairHash] = p
	c.state = "pending"
	c.ph = f.PairHash
	c.send(wire.Frame{T: wire.TypeHelloOK, Sid: p.sid, ExpireAt: p.exp.Unix()})
}

// onHS handles the live Noise handshake frames (§4.5): while pending, the
// agent's hs{seq:1} is stashed in the pairing slot and rides along with
// paired; once authed, hs is forwarded verbatim. hs never goes to the outbox:
// resume rebinds tickets but never re-runs the handshake, so a frame with no
// live peer is dropped.
func (r *Relay) onHS(c *conn, f wire.Frame) {
	if c.state == "pending" {
		p := r.pairs[c.ph]
		if p == nil || p.agent != c || f.Seq != wire.HSMsg1 {
			c.send(errFrame(wire.CodeUnauthenticated, "pending accepts only the agent's hs seq 1"))
			c.dead = true
			c.ws.CloseNow()
			return
		}
		p.hsMsg1 = f.Body
		return
	}
	if f.Sid != c.sid {
		c.send(errFrame(wire.CodeSessionNotFound, "hs sid does not match connection session"))
		return
	}
	s := r.sessions[c.sid]
	if s == nil {
		return
	}
	peer := s.conns[otherRole(c.role)]
	if peer == nil {
		return // live handshake frame: drop, never stash
	}
	if err := peer.sendErr(f); err != nil {
		s.conns[otherRole(c.role)] = nil
		peer.dead = true
		peer.ws.CloseNow()
	}
}

func (r *Relay) onPair(c *conn, f wire.Frame) {
	p := r.pairs[f.PairHash]
	if p == nil || time.Now().After(p.exp) {
		if p != nil {
			delete(r.pairs, f.PairHash)
		}
		c.send(errFrame(wire.CodePairNotFound, "no such pairing slot (wrong or expired code)"))
		return
	}
	p.attempts++
	if p.attempts > pairMaxAttempts {
		c.send(errFrame(wire.CodePairLocked, "pair attempts exhausted"))
		return
	}
	sid := p.sid // v2: sid was generated at hello and bound into the Noise prologue
	tkAgent, err := crypto.NewTicket()
	if err != nil {
		c.send(errFrame(wire.CodeInternal, err.Error()))
		return
	}
	tkClient, err := crypto.NewTicket()
	if err != nil {
		c.send(errFrame(wire.CodeInternal, err.Error()))
		return
	}
	s := &session{
		sid:   sid,
		conns: map[string]*conn{"agent": p.agent, "client": c},
		tickets: map[string]string{
			"agent":  crypto.TicketHash(tkAgent),
			"client": crypto.TicketHash(tkClient),
		},
		outbox: make(map[string][]outboxItem),
	}
	r.sessions[sid] = s
	delete(r.pairs, f.PairHash) // pair_hash is one-time: slot deleted on match
	p.agent.state, p.agent.sid, p.agent.role = "authed", sid, "agent"
	c.state, c.sid, c.role = "authed", sid, "client"
	// v2 (§4.5): the agent's paired carries no pek; the client's carries the
	// stashed Noise msg1 (empty if hs{seq:1} raced the match — it is then
	// forwarded verbatim by onHS instead).
	p.agent.send(wire.Frame{T: wire.TypePaired, Sid: sid, Ticket: tkAgent, Role: "agent"})
	c.send(wire.Frame{T: wire.TypePaired, Sid: sid, Ticket: tkClient, PeerKey: p.hsMsg1, Role: "client"})
}

func (r *Relay) onResume(c *conn, f wire.Frame) {
	s := r.sessions[f.Sid]
	if s == nil {
		c.send(errFrame(wire.CodeSessionNotFound, "session does not exist or was closed"))
		return
	}
	role := ""
	for _, rl := range []string{"agent", "client"} {
		if s.tickets[rl] == crypto.TicketHash(f.Ticket) {
			role = rl
			break
		}
	}
	if role == "" {
		c.send(errFrame(wire.CodeBadTicket, "ticket validation failed"))
		return
	}
	nt, err := crypto.NewTicket()
	if err != nil {
		c.send(errFrame(wire.CodeInternal, err.Error()))
		return
	}
	s.tickets[role] = crypto.TicketHash(nt) // tickets are one-time: rotate on resume
	if old := s.conns[role]; old != nil && old != c {
		old.dead = true
		old.ws.CloseNow()
	}
	s.conns[role] = c
	c.state, c.sid, c.role = "authed", f.Sid, role
	c.send(wire.Frame{T: wire.TypeResumed, Sid: f.Sid, Ticket: nt})
	// Drain the outbox in original order (requirement 3A.4).
	items := s.outbox[role]
	delete(s.outbox, role)
	now := time.Now()
	for _, it := range items {
		if now.Sub(it.at) <= outboxTTL {
			c.send(it.f)
		}
	}
}

func (r *Relay) onData(c *conn, f wire.Frame) {
	r.dataFrames++
	r.mids[f.MsgID] = struct{}{}
	if r.drop > 0 {
		r.drop--
		return
	}
	if r.reorder {
		buf := append(r.reorderBuf[f.MsgID], f)
		if !f.Last {
			r.reorderBuf[f.MsgID] = buf
			return
		}
		delete(r.reorderBuf, f.MsgID)
		for i, j := 0, len(buf)-1; i < j; i, j = i+1, j-1 {
			buf[i], buf[j] = buf[j], buf[i]
		}
		for _, ff := range buf {
			r.forward(c, ff)
		}
		return
	}
	r.forward(c, f)
}

func (r *Relay) forward(c *conn, f wire.Frame) {
	s := r.sessions[c.sid]
	if s == nil {
		return
	}
	peerRole := otherRole(c.role)
	peer := s.conns[peerRole]
	if peer != nil {
		if err := peer.sendErr(f); err != nil {
			s.conns[peerRole] = nil
			peer.dead = true
			peer.ws.CloseNow()
			r.enqueue(s, peerRole, f)
		}
		return
	}
	r.enqueue(s, peerRole, f)
}

func (r *Relay) enqueue(s *session, role string, f wire.Frame) {
	if len(s.outbox[role]) >= outboxMaxItems {
		return
	}
	s.outbox[role] = append(s.outbox[role], outboxItem{f: f, at: time.Now()})
}

func (r *Relay) onBye(c *conn, f wire.Frame) {
	r.byes++
	if s := r.sessions[c.sid]; s != nil {
		if peer := s.conns[otherRole(c.role)]; peer != nil {
			peer.send(f)
			peer.dead = true
			peer.ws.CloseNow()
		}
		delete(r.sessions, c.sid) // bye closes the session and its outbox
	}
	c.dead = true
	c.ws.CloseNow()
}

func otherRole(role string) string {
	if role == "agent" {
		return "client"
	}
	return "agent"
}

func (c *conn) send(f wire.Frame) { _ = c.sendErr(f) }

func (c *conn) sendErr(f wire.Frame) error {
	b, err := wire.Encode(f)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, b)
}

func errFrame(code, msg string) wire.Frame {
	return wire.Frame{T: wire.TypeErr, Code: code, Msg: msg}
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("stub: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
