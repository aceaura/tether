package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// --- helpers ---------------------------------------------------------------

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// startRelay boots a real single-process relay on a random port.
func startRelay(t *testing.T, cfg config, logw *syncBuffer) (*relay, string) {
	t.Helper()
	if logw == nil {
		logw = &syncBuffer{}
	}
	r := newRelay(cfg, logw, true)
	srv := httptest.NewServer(http.HandlerFunc(r.handleWS))
	t.Cleanup(func() {
		r.shutdown()
		srv.CloseClientConnections()
		srv.Close()
	})
	return r, "ws" + strings.TrimPrefix(srv.URL, "http")
}

func dial(t *testing.T, ctx context.Context, url string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func send(t *testing.T, ctx context.Context, c *websocket.Conn, f wire.Frame) {
	t.Helper()
	b, err := wire.Encode(f)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("write %s: %v", f.T, err)
	}
}

func recv(t *testing.T, ctx context.Context, c *websocket.Conn) wire.Frame {
	t.Helper()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	f, err := wire.Decode(b)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return f
}

// recvRaw reads one message without decoding it, so tests can assert on the
// exact bytes on the wire.
func recvRaw(t *testing.T, ctx context.Context, c *websocket.Conn) []byte {
	t.Helper()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return b
}

func recvType(t *testing.T, ctx context.Context, c *websocket.Conn, want wire.Type) wire.Frame {
	t.Helper()
	f := recv(t, ctx, c)
	if f.T != want {
		t.Fatalf("got frame %s (code=%q msg=%q), want %s", f.T, f.Code, f.Msg, want)
	}
	return f
}

func expectErrCode(t *testing.T, ctx context.Context, c *websocket.Conn, code string) {
	t.Helper()
	f := recvType(t, ctx, c, wire.TypeErr)
	if f.Code != code {
		t.Fatalf("err code = %q, want %q (msg=%q)", f.Code, code, f.Msg)
	}
}

func expectClosed(t *testing.T, ctx context.Context, c *websocket.Conn) {
	t.Helper()
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, _, err := c.Read(rctx); err == nil {
		t.Fatalf("expected connection to be closed, got a frame")
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func randPub() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func pairHash(code string) string {
	sum := sha256.Sum256([]byte("tether-pair-v1|" + code))
	return hex.EncodeToString(sum[:])
}

func dataFrame(sid, mid string, seq int, last bool, payload []byte) wire.Frame {
	return wire.Frame{
		T: wire.TypeData, Sid: sid, MsgID: mid, Seq: seq, Last: last,
		Body: base64.StdEncoding.EncodeToString(payload),
	}
}

type pairedSession struct {
	agent, client       *websocket.Conn
	sid                 string
	tkAgent, tkClient   string
	fa, fc              wire.Frame // the paired frames each side received
	rawAgent, rawClient []byte     // their exact wire bytes
}

// pairSession runs the full v2 hello/hs/pair handshake (design.md §4.5) and
// returns both ends. The "msg1" blob stands in for a real Noise msg1: the
// relay never parses it, only stashes and forwards it.
func pairSession(t *testing.T, ctx context.Context, url, code string) pairedSession {
	t.Helper()
	return pairSessionMode(t, ctx, url, code, false, 3600)
}

// pairSessionMode is pairSession with an explicit hello.long request and an
// explicit hello.ttl (requirement 4.2). long=false must stay byte-identical
// to the short-lived path.
func pairSessionMode(t *testing.T, ctx context.Context, url, code string, long bool, ttlSec int64) pairedSession {
	t.Helper()
	ph := pairHash(code)
	msg1 := randPub()

	agent := dial(t, ctx, url)
	send(t, ctx, agent, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, TTLSec: ttlSec, Long: long})
	hok := recvType(t, ctx, agent, wire.TypeHelloOK)
	if hok.Sid == "" {
		t.Fatal("hello_ok must carry the sid since v2")
	}
	send(t, ctx, agent, wire.Frame{T: wire.TypeHS, Sid: hok.Sid, Seq: wire.HSMsg1, Body: msg1})

	client := dial(t, ctx, url)
	send(t, ctx, client, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph})

	rawA := recvRaw(t, ctx, agent)
	rawC := recvRaw(t, ctx, client)
	fa, err := wire.Decode(rawA)
	if err != nil {
		t.Fatalf("decode agent paired: %v", err)
	}
	fc, err := wire.Decode(rawC)
	if err != nil {
		t.Fatalf("decode client paired: %v", err)
	}
	if fa.T != wire.TypePaired || fc.T != wire.TypePaired {
		t.Fatalf("got frames %s / %s, want paired", fa.T, fc.T)
	}
	if fa.Sid != fc.Sid || fa.Sid == "" || fa.Sid != hok.Sid {
		t.Fatalf("sid mismatch: hello_ok=%q agent=%q client=%q", hok.Sid, fa.Sid, fc.Sid)
	}
	if fa.Role != "agent" || fc.Role != "client" {
		t.Fatalf("roles: agent=%q client=%q", fa.Role, fc.Role)
	}
	if fa.PeerKey != "" {
		t.Fatalf("agent pek = %q, want empty", fa.PeerKey)
	}
	// hs{seq:1} may lose the race to pair: then pek is empty and msg1 must
	// arrive live, strictly after paired.
	if fc.PeerKey == "" {
		hs := recvType(t, ctx, client, wire.TypeHS)
		if hs.Seq != wire.HSMsg1 || hs.Body != msg1 {
			t.Fatalf("live hs after paired: seq=%d body match=%v", hs.Seq, hs.Body == msg1)
		}
	} else if fc.PeerKey != msg1 {
		t.Fatalf("client pek = %q, want stashed msg1", fc.PeerKey)
	}
	if fa.Ticket == "" || fc.Ticket == "" || fa.Ticket == fc.Ticket {
		t.Fatalf("tickets must be distinct and non-empty")
	}
	return pairedSession{
		agent: agent, client: client, sid: fa.Sid,
		tkAgent: fa.Ticket, tkClient: fc.Ticket,
		fa: fa, fc: fc, rawAgent: rawA, rawClient: rawC,
	}
}

func (r *relay) getSession(sid string) *session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[sid]
}

// sessionExp reads a session's current expiry under the relay lock.
func (r *relay) sessionExp(sid string) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sid]
	if s == nil {
		return time.Time{}, false
	}
	return s.exp, true
}

// sessionDetached reads one role's detach clock under the relay lock.
func (r *relay) sessionDetached(sid, role string) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sid]
	if s == nil {
		return time.Time{}, false
	}
	if role == "agent" {
		return s.agentDetachedSince, true
	}
	return s.clientDetachedSince, true
}

// --- tests -----------------------------------------------------------------

func TestHelloPairMatch(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "ABCD1234")
	if ps.sid == "" {
		t.Fatal("no sid")
	}
	// Slot consumed: a second pair on the same hash finds nothing.
	c2 := dial(t, ctx, url)
	send(t, ctx, c2, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: pairHash("ABCD1234"), PubKey: randPub()})
	expectErrCode(t, ctx, c2, wire.CodePairNotFound)
}

func TestDataForwardBidirectional(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "DATA1234")

	c2a := []byte("client->agent payload \x00\x01\x02 binary")
	send(t, ctx, ps.client, dataFrame(ps.sid, "m1", 0, true, c2a))
	got := recvType(t, ctx, ps.agent, wire.TypeData)
	if got.MsgID != "m1" || got.Seq != 0 || !got.Last || got.Body != base64.StdEncoding.EncodeToString(c2a) {
		t.Fatalf("agent received altered frame: %+v", got)
	}
	raw, _ := base64.StdEncoding.DecodeString(got.Body)
	if !bytes.Equal(raw, c2a) {
		t.Fatalf("byte mismatch client->agent")
	}

	a2c := []byte("agent->client reply 你好")
	send(t, ctx, ps.agent, dataFrame(ps.sid, "m2", 0, true, a2c))
	got = recvType(t, ctx, ps.client, wire.TypeData)
	raw, _ = base64.StdEncoding.DecodeString(got.Body)
	if !bytes.Equal(raw, a2c) || got.MsgID != "m2" {
		t.Fatalf("byte mismatch agent->client")
	}
}

func TestDataUnauthenticated(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	c := dial(t, ctx, url)
	// state=new: data is not allowed.
	send(t, ctx, c, dataFrame("whatever", "m1", 0, true, []byte("x")))
	expectErrCode(t, ctx, c, wire.CodeUnauthenticated)
	expectClosed(t, ctx, c)
}

func TestResumeBadTicket(t *testing.T) {
	ctx := testCtx(t)
	r, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "RSUME123")

	c := dial(t, ctx, url)
	send(t, ctx, c, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: "bogus-ticket"})
	expectErrCode(t, ctx, c, wire.CodeBadTicket)
	// Session unchanged.
	if s := r.getSession(ps.sid); s == nil || s.tkAgentHash != ticketHash(ps.tkAgent) {
		t.Fatalf("session mutated by bad ticket")
	}
	// Unknown session.
	send(t, ctx, c, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: "nope", Ticket: ps.tkAgent})
	expectErrCode(t, ctx, c, wire.CodeSessionNotFound)
	// Correct ticket on the same still-new connection succeeds.
	send(t, ctx, c, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: ps.tkAgent})
	rf := recvType(t, ctx, c, wire.TypeResumed)
	if rf.Ticket == ps.tkAgent || rf.Ticket == "" {
		t.Fatalf("ticket not rotated")
	}
}

func TestResumeRedeliversOutboxInOrder(t *testing.T) {
	ctx := testCtx(t)
	r, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "OUTBX123")

	// Agent drops; wait for the server to mark it detached.
	_ = ps.agent.CloseNow()
	waitFor(t, "agent detached", func() bool {
		s := r.getSession(ps.sid)
		return s != nil && s.agent == nil
	})

	// Client sends three chunks while the agent is gone.
	payloads := [][]byte{[]byte("chunk-0"), []byte("chunk-1"), []byte("chunk-2")}
	for i, p := range payloads {
		send(t, ctx, ps.client, dataFrame(ps.sid, "m1", i, i == 2, p))
	}
	waitFor(t, "3 buffered", func() bool {
		s := r.getSession(ps.sid)
		return s != nil && len(s.outbox["agent"]) == 3
	})

	// Agent reconnects and resumes with its original ticket.
	agent2 := dial(t, ctx, url)
	send(t, ctx, agent2, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: ps.tkAgent})
	rf := recvType(t, ctx, agent2, wire.TypeResumed)
	if rf.Ticket == ps.tkAgent {
		t.Fatalf("ticket not rotated on resume")
	}
	for i, p := range payloads {
		got := recvType(t, ctx, agent2, wire.TypeData)
		if got.Seq != i || got.MsgID != "m1" {
			t.Fatalf("outbox order wrong at %d: %+v", i, got)
		}
		raw, _ := base64.StdEncoding.DecodeString(got.Body)
		if !bytes.Equal(raw, p) {
			t.Fatalf("outbox payload %d mismatch", i)
		}
	}
	// Outbox drained.
	waitFor(t, "outbox empty", func() bool {
		s := r.getSession(ps.sid)
		return s != nil && len(s.outbox["agent"]) == 0
	})
	// Old ticket is now invalid (one-time).
	c3 := dial(t, ctx, url)
	send(t, ctx, c3, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: ps.tkAgent})
	expectErrCode(t, ctx, c3, wire.CodeBadTicket)
}

func TestByeClosesSession(t *testing.T) {
	ctx := testCtx(t)
	r, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "BYE12345")

	send(t, ctx, ps.client, wire.Frame{T: wire.TypeBye, Sid: ps.sid, Msg: "done"})
	bye := recvType(t, ctx, ps.agent, wire.TypeBye)
	if bye.Msg != "done" {
		t.Fatalf("bye msg = %q", bye.Msg)
	}
	waitFor(t, "session removed", func() bool { return r.getSession(ps.sid) == nil })
	expectClosed(t, ctx, ps.agent)
	expectClosed(t, ctx, ps.client)

	// Resume after bye: session gone.
	c := dial(t, ctx, url)
	send(t, ctx, c, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: ps.tkClient})
	expectErrCode(t, ctx, c, wire.CodeSessionNotFound)
}

func TestPairCollision(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	ph := pairHash("COLLIDE1")
	ap := randPub()

	a1 := dial(t, ctx, url)
	send(t, ctx, a1, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: ap, TTLSec: 3600})
	recvType(t, ctx, a1, wire.TypeHelloOK)

	a2 := dial(t, ctx, url)
	send(t, ctx, a2, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: randPub(), TTLSec: 3600})
	expectErrCode(t, ctx, a2, wire.CodePairCollision)

	// Original slot intact: client matches a1, not a2. No hs{seq:1} was sent
	// on this slot, so the client's paired carries an empty pek (v2).
	client := dial(t, ctx, url)
	send(t, ctx, client, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph})
	fa := recvType(t, ctx, a1, wire.TypePaired)
	if fa.PeerKey != "" || fa.Role != "agent" {
		t.Fatalf("a1 not matched correctly: %+v", fa)
	}
	recvType(t, ctx, client, wire.TypePaired)
}

// v2 (§4.5): authed hs frames are forwarded verbatim in both directions.
func TestHSForwardedAuthed(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "HSFWD123")

	msg2 := randPub()
	send(t, ctx, ps.client, wire.Frame{T: wire.TypeHS, Sid: ps.sid, Seq: wire.HSMsg2, Body: msg2})
	got := recvType(t, ctx, ps.agent, wire.TypeHS)
	if got.Seq != wire.HSMsg2 || got.Body != msg2 || got.Sid != ps.sid {
		t.Fatalf("hs seq2 altered in transit: %+v", got)
	}
	msg3 := randPub()
	send(t, ctx, ps.agent, wire.Frame{T: wire.TypeHS, Sid: ps.sid, Seq: wire.HSMsg3, Body: msg3})
	got = recvType(t, ctx, ps.client, wire.TypeHS)
	if got.Seq != wire.HSMsg3 || got.Body != msg3 {
		t.Fatalf("hs seq3 altered in transit: %+v", got)
	}
}

// v2 (§4.5): hs is a live handshake frame — with the peer detached it is
// dropped, never stashed in the outbox, and resume does not replay it.
func TestHSDroppedWhenPeerGone(t *testing.T) {
	ctx := testCtx(t)
	r, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "HSDROP12")

	_ = ps.agent.CloseNow()
	waitFor(t, "agent detached", func() bool {
		s := r.getSession(ps.sid)
		return s != nil && s.agent == nil
	})
	send(t, ctx, ps.client, wire.Frame{T: wire.TypeHS, Sid: ps.sid, Seq: wire.HSMsg2, Body: randPub()})
	// Same-connection ordering barrier: once pong arrives, the hs was processed.
	send(t, ctx, ps.client, wire.Frame{T: wire.TypePing, Sid: ps.sid})
	recvType(t, ctx, ps.client, wire.TypePong)
	if s := r.getSession(ps.sid); s == nil || len(s.outbox["agent"]) != 0 {
		t.Fatal("live hs frame was stashed in the outbox")
	}
	// Resume drains nothing: the dropped hs must not reappear.
	agent2 := dial(t, ctx, url)
	send(t, ctx, agent2, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: ps.tkAgent})
	recvType(t, ctx, agent2, wire.TypeResumed)
	rctx, rcancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer rcancel()
	if _, b, err := agent2.Read(rctx); err == nil {
		t.Fatalf("resume replayed a live handshake frame: %s", b)
	}
}

func TestPairAttemptsLocked(t *testing.T) {
	ctx := testCtx(t)
	r, url := startRelay(t, defaultConfig(), nil)
	ph := pairHash("LOCK1234")

	agent := dial(t, ctx, url)
	send(t, ctx, agent, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: randPub(), TTLSec: 3600})
	recvType(t, ctx, agent, wire.TypeHelloOK)
	// Agent goes away; slot persists but its conn is dead.
	_ = agent.CloseNow()
	waitFor(t, "slot agent dead", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		s := r.pairs[ph]
		return s != nil && s.agent.dead
	})

	client := dial(t, ctx, url)
	for i := 1; i <= PairMaxAttempts; i++ {
		send(t, ctx, client, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph, PubKey: randPub()})
		expectErrCode(t, ctx, client, wire.CodePeerGone)
	}
	// Next claim exceeds the attempt budget.
	send(t, ctx, client, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph, PubKey: randPub()})
	expectErrCode(t, ctx, client, wire.CodePairLocked)
}

func TestPairIPRateLimited(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	c := dial(t, ctx, url)
	for i := 0; i < IPMaxPairAttempts; i++ {
		send(t, ctx, c, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: pairHash(fmt.Sprintf("missing%d", i)), PubKey: randPub()})
		expectErrCode(t, ctx, c, wire.CodePairNotFound)
	}
	send(t, ctx, c, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: pairHash("one-more"), PubKey: randPub()})
	expectErrCode(t, ctx, c, wire.CodeRateLimited)
}

func TestHelloIPRateLimited(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	for i := 0; i < HelloMaxPerIP; i++ {
		c := dial(t, ctx, url)
		send(t, ctx, c, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: pairHash(fmt.Sprintf("h%d", i)), PubKey: randPub(), TTLSec: 3600})
		recvType(t, ctx, c, wire.TypeHelloOK)
	}
	c := dial(t, ctx, url)
	send(t, ctx, c, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: pairHash("h-last"), PubKey: randPub(), TTLSec: 3600})
	expectErrCode(t, ctx, c, wire.CodeRateLimited)
}

func TestBadVersion(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	c := dial(t, ctx, url)
	send(t, ctx, c, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion + 1, PairHash: pairHash("V"), PubKey: randPub()})
	expectErrCode(t, ctx, c, wire.CodeBadVersion)
	expectClosed(t, ctx, c)
}

func TestPingPong(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "PING1234")
	send(t, ctx, ps.client, wire.Frame{T: wire.TypePing, Sid: ps.sid})
	recvType(t, ctx, ps.client, wire.TypePong)
	send(t, ctx, ps.agent, wire.Frame{T: wire.TypePing, Sid: ps.sid})
	recvType(t, ctx, ps.agent, wire.TypePong)
}

func TestPingRejectsMissingSession(t *testing.T) {
	for _, role := range []string{"agent", "client"} {
		t.Run(role, func(t *testing.T) {
			ctx := testCtx(t)
			r, url := startRelay(t, defaultConfig(), nil)
			ps := pairSession(t, ctx, url, "PINGGONE")
			r.mu.Lock()
			delete(r.sessions, ps.sid)
			r.mu.Unlock()
			c := ps.agent
			if role == "client" {
				c = ps.client
			}
			send(t, ctx, c, wire.Frame{T: wire.TypePing, Sid: ps.sid})
			expectErrCode(t, ctx, c, wire.CodeSessionNotFound)
		})
	}
}

func TestPendingAgentDataRejected(t *testing.T) {
	ctx := testCtx(t)
	_, url := startRelay(t, defaultConfig(), nil)
	agent := dial(t, ctx, url)
	send(t, ctx, agent, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: pairHash("PEND1234"), PubKey: randPub(), TTLSec: 3600})
	recvType(t, ctx, agent, wire.TypeHelloOK)
	// pending: data not allowed until matched.
	send(t, ctx, agent, dataFrame("x", "m1", 0, true, []byte("y")))
	expectErrCode(t, ctx, agent, wire.CodeUnauthenticated)
}

func TestLogsNeverContainBody(t *testing.T) {
	ctx := testCtx(t)
	logw := &syncBuffer{}
	_, url := startRelay(t, defaultConfig(), logw)
	ps := pairSession(t, ctx, url, "LOG12345")

	secret := []byte("TOP-SECRET-PLAINTEXT-命令内容")
	send(t, ctx, ps.client, dataFrame(ps.sid, "m1", 0, true, secret))
	recvType(t, ctx, ps.agent, wire.TypeData)

	// The forward log is written just after the peer write; wait for it so the
	// assertion is not racy against the server goroutine.
	waitFor(t, "data route logged", func() bool {
		return strings.Contains(logw.String(), "\"route\":\"data\"")
	})
	logs := logw.String()
	if strings.Contains(logs, string(secret)) {
		t.Fatalf("logs leaked plaintext body")
	}
	if strings.Contains(logs, base64.StdEncoding.EncodeToString(secret)) {
		t.Fatalf("logs leaked base64 body")
	}
}

func TestSweepExpiresPairSlot(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.pairCodeTTL = 60 * time.Millisecond
	cfg.sweepInterval = 10 * time.Millisecond
	r, url := startRelay(t, cfg, nil)
	ph := pairHash("EXPIRE12")

	agent := dial(t, ctx, url)
	send(t, ctx, agent, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: randPub(), TTLSec: 3600})
	recvType(t, ctx, agent, wire.TypeHelloOK)

	waitFor(t, "pair slot swept", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.pairs) == 0
	})
	client := dial(t, ctx, url)
	send(t, ctx, client, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph, PubKey: randPub()})
	expectErrCode(t, ctx, client, wire.CodePairNotFound)
}

func TestSweepClosesUnauthedConn(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.connAuthWindow = 60 * time.Millisecond
	cfg.sweepInterval = 10 * time.Millisecond
	r, url := startRelay(t, cfg, nil)
	c := dial(t, ctx, url)
	waitFor(t, "unauthed conn swept", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.conns) == 0
	})
	expectClosed(t, ctx, c)
}

func TestShutdownClosesConnections(t *testing.T) {
	ctx := testCtx(t)
	r, url := startRelay(t, defaultConfig(), nil)
	ps := pairSession(t, ctx, url, "SHUT1234")
	r.shutdown()
	expectClosed(t, ctx, ps.agent)
	expectClosed(t, ctx, ps.client)
}

func TestTLSRelayEquivalent(t *testing.T) {
	ctx := testCtx(t)
	r := newRelay(defaultConfig(), &syncBuffer{}, true)
	srv := httptest.NewTLSServer(http.HandlerFunc(r.handleWS))
	t.Cleanup(func() {
		r.shutdown()
		srv.CloseClientConnections()
		srv.Close()
	})
	url := "wss" + strings.TrimPrefix(srv.URL, "https")
	// srv.Client() trusts the test certificate.
	dialTLS := func() *websocket.Conn {
		c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: srv.Client()})
		if err != nil {
			t.Fatalf("tls dial: %v", err)
		}
		t.Cleanup(func() { _ = c.CloseNow() })
		return c
	}
	ph := pairHash("TLS12345")
	ap, cp := randPub(), randPub()
	agent := dialTLS()
	send(t, ctx, agent, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: ap, TTLSec: 3600})
	recvType(t, ctx, agent, wire.TypeHelloOK)
	client := dialTLS()
	send(t, ctx, client, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph, PubKey: cp})
	fa := recvType(t, ctx, agent, wire.TypePaired)
	fc := recvType(t, ctx, client, wire.TypePaired)
	if fa.Sid != fc.Sid {
		t.Fatalf("tls sid mismatch")
	}
	payload := []byte("over-tls")
	send(t, ctx, client, dataFrame(fa.Sid, "m1", 0, true, payload))
	got := recvType(t, ctx, agent, wire.TypeData)
	raw, _ := base64.StdEncoding.DecodeString(got.Body)
	if !bytes.Equal(raw, payload) {
		t.Fatalf("tls data mismatch")
	}
}

// --- long sessions (requirements 4.2 / 4.3 / 4.4 / 4.5) --------------------

// A hello carrying long=true yields a lease (exp = now+leaseSec) instead of
// the fixed ttl+grace deadline, and both paired frames echo long.
func TestLongSessionPairedEchoesLong(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.leaseSec = 30 * time.Minute
	r, url := startRelay(t, cfg, nil)
	ps := pairSessionMode(t, ctx, url, "LONGECHO", true, 3600)

	if !ps.fa.Long || !ps.fc.Long {
		t.Fatalf("paired must echo long to both ends: agent=%v client=%v", ps.fa.Long, ps.fc.Long)
	}
	s := r.getSession(ps.sid)
	if s == nil || !s.long {
		t.Fatal("session was not marked long")
	}
	if want := s.created.Add(cfg.leaseSec); !s.exp.Equal(want) {
		t.Fatalf("long exp = %v, want created+lease %v", s.exp, want)
	}
}

// Requirement 4.2: a long session renews its lease on activity (data / ping)
// whenever less than half of it is left, and never expires on a deadline.
func TestLongSessionRenewsOnActivity(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.leaseSec = 400 * time.Millisecond
	cfg.sweepInterval = 10 * time.Millisecond
	r, url := startRelay(t, cfg, nil)
	ps := pairSessionMode(t, ctx, url, "LONGRENW", true, 3600)

	exp0, ok := r.sessionExp(ps.sid)
	if !ok {
		t.Fatal("no session")
	}
	// More than half the lease left: no renewal (throttled, like the
	// conditional UpdateItem on relay-lambda).
	send(t, ctx, ps.client, wire.Frame{T: wire.TypePing, Sid: ps.sid})
	recvType(t, ctx, ps.client, wire.TypePong)
	if got, _ := r.sessionExp(ps.sid); !got.Equal(exp0) {
		t.Fatalf("lease renewed too early: %v -> %v", exp0, got)
	}

	// Below half the lease: a ping renews it back to now+lease.
	waitFor(t, "lease below half", func() bool {
		exp, ok := r.sessionExp(ps.sid)
		return ok && time.Until(exp) < cfg.leaseSec/2
	})
	before, _ := r.sessionExp(ps.sid)
	send(t, ctx, ps.client, wire.Frame{T: wire.TypePing, Sid: ps.sid})
	recvType(t, ctx, ps.client, wire.TypePong)
	after, _ := r.sessionExp(ps.sid)
	if !after.After(before) {
		t.Fatalf("ping did not renew the lease: %v -> %v", before, after)
	}
	if left := time.Until(after); left > cfg.leaseSec || left < cfg.leaseSec/2 {
		t.Fatalf("renewed lease left = %v, want ~%v", left, cfg.leaseSec)
	}

	// Data renews too.
	waitFor(t, "lease below half again", func() bool {
		exp, ok := r.sessionExp(ps.sid)
		return ok && time.Until(exp) < cfg.leaseSec/2
	})
	before, _ = r.sessionExp(ps.sid)
	send(t, ctx, ps.client, dataFrame(ps.sid, "m1", 0, true, []byte("keep-alive payload")))
	recvType(t, ctx, ps.agent, wire.TypeData)
	after, _ = r.sessionExp(ps.sid)
	if !after.After(before) {
		t.Fatalf("data did not renew the lease: %v -> %v", before, after)
	}

	// The session is still alive past the original lease deadline: activity
	// keeps it, no fixed expiry (requirement 4.2).
	for time.Now().Before(exp0.Add(100 * time.Millisecond)) {
		send(t, ctx, ps.client, wire.Frame{T: wire.TypePing, Sid: ps.sid})
		recvType(t, ctx, ps.client, wire.TypePong)
		time.Sleep(40 * time.Millisecond)
	}
	if r.getSession(ps.sid) == nil {
		t.Fatal("long session expired on a fixed deadline despite activity")
	}
}

// Requirement 4.3: only a session whose two roles stayed detached longer
// than detachedGrace is reclaimed; one detached side is never enough.
func TestLongSessionReclaimedAfterBothDetached(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.leaseSec = time.Hour // the lease must not be the reason here
	cfg.detachedGraceSec = 200 * time.Millisecond
	cfg.sweepInterval = 10 * time.Millisecond
	r, url := startRelay(t, cfg, nil)
	ps := pairSessionMode(t, ctx, url, "LONGDET1", true, 3600)

	_ = ps.agent.CloseNow()
	waitFor(t, "agent detached", func() bool {
		s := r.getSession(ps.sid)
		return s != nil && s.agent == nil
	})
	time.Sleep(2 * cfg.detachedGraceSec)
	if r.getSession(ps.sid) == nil {
		t.Fatal("long session reclaimed while one side was still attached")
	}

	_ = ps.client.CloseNow()
	waitFor(t, "long session reclaimed", func() bool { return r.getSession(ps.sid) == nil })
}

// Requirement 4.3 / 4.2: resume echoes long, clears that role's detach
// clock and renews the lease.
func TestLongSessionResumeEchoesLongAndRenews(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.leaseSec = 400 * time.Millisecond
	cfg.detachedGraceSec = 5 * time.Second
	cfg.sweepInterval = 10 * time.Millisecond
	r, url := startRelay(t, cfg, nil)
	ps := pairSessionMode(t, ctx, url, "LONGRESM", true, 3600)

	_ = ps.agent.CloseNow()
	waitFor(t, "agent detached", func() bool {
		s := r.getSession(ps.sid)
		return s != nil && s.agent == nil
	})
	if since, _ := r.sessionDetached(ps.sid, "agent"); since.IsZero() {
		t.Fatal("detach clock not started for the agent role")
	}
	waitFor(t, "lease below half", func() bool {
		exp, ok := r.sessionExp(ps.sid)
		return ok && time.Until(exp) < cfg.leaseSec/2
	})
	before, _ := r.sessionExp(ps.sid)

	agent2 := dial(t, ctx, url)
	send(t, ctx, agent2, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: ps.tkAgent})
	rf := recvType(t, ctx, agent2, wire.TypeResumed)
	if !rf.Long {
		t.Fatal("resumed must echo long")
	}
	after, ok := r.sessionExp(ps.sid)
	if !ok || !after.After(before) {
		t.Fatalf("resume did not renew the lease: %v -> %v", before, after)
	}
	if since, _ := r.sessionDetached(ps.sid, "agent"); !since.IsZero() {
		t.Fatal("resume must clear the detach clock of the resumed role")
	}
	if s := r.getSession(ps.sid); s == nil || s.agent == nil {
		t.Fatal("resumed role not rebound")
	}
}

// Requirement 4.3: bye reclaims a long session immediately, regardless of
// the lease and the detached grace.
func TestLongSessionByeReclaimsImmediately(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.leaseSec = time.Hour
	cfg.detachedGraceSec = time.Hour
	cfg.sweepInterval = time.Hour // the sweep cannot be the reason
	r, url := startRelay(t, cfg, nil)
	ps := pairSessionMode(t, ctx, url, "LONGBYE1", true, 3600)

	send(t, ctx, ps.client, wire.Frame{T: wire.TypeBye, Sid: ps.sid, Msg: "user stop"})
	bye := recvType(t, ctx, ps.agent, wire.TypeBye)
	if bye.Msg != "user stop" {
		t.Fatalf("bye msg = %q", bye.Msg)
	}
	waitFor(t, "session removed", func() bool { return r.getSession(ps.sid) == nil })

	c := dial(t, ctx, url)
	send(t, ctx, c, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: ps.tkAgent})
	expectErrCode(t, ctx, c, wire.CodeSessionNotFound)
}

// Requirement 4.4: without hello.long nothing changes — no long field on the
// wire, exp = now + ttl + grace, and the fixed expiry still reclaims the
// session (resume → session_not_found).
func TestShortSessionUnaffected(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.sessionGrace = 300 * time.Millisecond
	cfg.sweepInterval = 10 * time.Millisecond
	r, url := startRelay(t, cfg, nil)
	ps := pairSession(t, ctx, url, "SHORT123")

	if ps.fa.Long || ps.fc.Long {
		t.Fatalf("short-lived paired must not echo long: %+v / %+v", ps.fa, ps.fc)
	}
	if bytes.Contains(ps.rawAgent, []byte("long")) || bytes.Contains(ps.rawClient, []byte("long")) {
		t.Fatalf("short-lived paired bytes changed: %s / %s", ps.rawAgent, ps.rawClient)
	}
	s := r.getSession(ps.sid)
	if s == nil || s.long {
		t.Fatal("short-lived session must not be marked long")
	}
	if want := s.created.Add(time.Second*3600 + cfg.sessionGrace); !s.exp.Equal(want) {
		t.Fatalf("short-lived exp = %v, want created+ttl+grace %v", s.exp, want)
	}
	// No renewal for short-lived sessions: activity never moves exp.
	send(t, ctx, ps.client, wire.Frame{T: wire.TypePing, Sid: ps.sid})
	recvType(t, ctx, ps.client, wire.TypePong)
	if got, _ := r.sessionExp(ps.sid); !got.Equal(s.exp) {
		t.Fatalf("short-lived lease must not renew: %v -> %v", s.exp, got)
	}
	// Resume still rejects on a fixed deadline.
	shortCfg := defaultConfig()
	shortCfg.sessionGrace = 200 * time.Millisecond
	shortCfg.sweepInterval = 10 * time.Millisecond
	r2, url2 := startRelay(t, shortCfg, nil)
	ps2 := pairSessionMode(t, ctx, url2, "SHORTEXP", false, 1)
	_ = ps2.agent.CloseNow()
	waitFor(t, "short session swept", func() bool { return r2.getSession(ps2.sid) == nil })
	c := dial(t, ctx, url2)
	send(t, ctx, c, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps2.sid, Ticket: ps2.tkAgent})
	expectErrCode(t, ctx, c, wire.CodeSessionNotFound)
}

// Requirement 4.5: resume frames never consume the per-IP hello budget.
func TestResumeDoesNotConsumeHelloBudget(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.helloMaxPerIP = 2
	cfg.connectMaxPerIP = 100
	_, url := startRelay(t, cfg, nil)
	ps := pairSession(t, ctx, url, "RSBUDGET") // burns one hello

	// Far more resume dials than the hello budget allows.
	tk := ps.tkAgent
	for i := 0; i < 10; i++ {
		c := dial(t, ctx, url)
		send(t, ctx, c, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: ps.sid, Ticket: tk})
		rf := recvType(t, ctx, c, wire.TypeResumed)
		tk = rf.Ticket
		_ = c.CloseNow()
	}

	// The hello budget still has exactly one slot left.
	c := dial(t, ctx, url)
	send(t, ctx, c, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: pairHash("budget-2"), TTLSec: 3600})
	recvType(t, ctx, c, wire.TypeHelloOK)
	// And it is exhausted on the next hello — resume did not extend it.
	c2 := dial(t, ctx, url)
	send(t, ctx, c2, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: pairHash("budget-3"), TTLSec: 3600})
	expectErrCode(t, ctx, c2, wire.CodeRateLimited)
}

// Requirement 4.5: the dial budget (connectMaxPerIP) is separate from the
// hello frame budget.
func TestConnectBudgetSeparateFromHello(t *testing.T) {
	ctx := testCtx(t)
	cfg := defaultConfig()
	cfg.connectMaxPerIP = 3
	cfg.helloMaxPerIP = 20
	_, url := startRelay(t, cfg, nil)

	var last *websocket.Conn
	for i := 0; i < 3; i++ {
		last = dial(t, ctx, url)
	}
	c := dial(t, ctx, url)
	f := recvType(t, ctx, c, wire.TypeErr)
	if f.Code != wire.CodeRateLimited {
		t.Fatalf("dial over budget: code = %q, want %q", f.Code, wire.CodeRateLimited)
	}
	expectClosed(t, ctx, c)

	// The hello budget is untouched by the dial budget.
	send(t, ctx, last, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: pairHash("conn-budget"), TTLSec: 3600})
	recvType(t, ctx, last, wire.TypeHelloOK)
}
