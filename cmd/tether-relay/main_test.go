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
	agent, client     *websocket.Conn
	sid               string
	tkAgent, tkClient string
}

// pairSession runs the full v2 hello/hs/pair handshake (design.md §4.5) and
// returns both ends. The "msg1" blob stands in for a real Noise msg1: the
// relay never parses it, only stashes and forwards it.
func pairSession(t *testing.T, ctx context.Context, url, code string) pairedSession {
	t.Helper()
	ph := pairHash(code)
	msg1 := randPub()

	agent := dial(t, ctx, url)
	send(t, ctx, agent, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, TTLSec: 3600})
	hok := recvType(t, ctx, agent, wire.TypeHelloOK)
	if hok.Sid == "" {
		t.Fatal("hello_ok must carry the sid since v2")
	}
	send(t, ctx, agent, wire.Frame{T: wire.TypeHS, Sid: hok.Sid, Seq: wire.HSMsg1, Body: msg1})

	client := dial(t, ctx, url)
	send(t, ctx, client, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph})

	fa := recvType(t, ctx, agent, wire.TypePaired)
	fc := recvType(t, ctx, client, wire.TypePaired)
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
	return pairedSession{agent: agent, client: client, sid: fa.Sid, tkAgent: fa.Ticket, tkClient: fc.Ticket}
}

func (r *relay) getSession(sid string) *session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[sid]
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
