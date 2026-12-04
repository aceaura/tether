package wss

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/wire"
)

// By default all tests run against the in-process stub relay (requirement
// 14.2): no AWS credentials, no external network. With TETHER_WSS_RELAY=real
// they run against a freshly built tether-relay process behind a
// fault-injection WS proxy (task 17, see relay_real_test.go). Reconnection
// uses an injected short backoff so the suite finishes in seconds.

func testOpts() Options {
	return Options{
		Backoff:       func(int) time.Duration { return 10 * time.Millisecond },
		SweepInterval: 20 * time.Millisecond,
	}
}

func newCode(t *testing.T) string {
	t.Helper()
	code, err := crypto.NewPairCode()
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// pairUp runs Hello (agent) and Pair (client) against the test relay and
// returns client conn, agent conn and the client-side PairedInfo.
func pairUp(t *testing.T, r testRelay, code string, opts Options) (*Conn, *Conn, PairedInfo) {
	t.Helper()
	ctx := testCtx(t)
	type hres struct {
		c   *Conn
		err error
	}
	ch := make(chan hres, 1)
	go func() {
		c, _, err := Hello(ctx, HelloOptions{URL: r.URL(), Code: code, TTL: time.Hour, Options: opts})
		ch <- hres{c, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for r.PendingPairs() == 0 {
		select {
		case hr := <-ch:
			t.Fatalf("hello failed before registering a slot: %v", hr.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("hello pairing slot never registered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cc, info, err := Pair(ctx, PairOptions{URL: r.URL(), Code: code, Options: opts})
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	hr := <-ch
	if hr.err != nil {
		t.Fatalf("hello: %v", hr.err)
	}
	t.Cleanup(func() { cc.Close(); hr.c.Close() })
	return cc, hr.c, info
}

func env(t *testing.T, body string) transport.Envelope {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return transport.Envelope{Kind: transport.KindCmd, Body: b}
}

func recvEnv(t *testing.T, c *Conn, wait time.Duration) transport.Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	e, err := c.Recv(ctx)
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	return e
}

func assertEnv(t *testing.T, got, want transport.Envelope) {
	t.Helper()
	if got.Kind != want.Kind || !bytes.Equal(got.Body, want.Body) {
		t.Fatalf("envelope mismatch: got kind=%s len=%d, want kind=%s len=%d",
			got.Kind, len(got.Body), want.Kind, len(want.Body))
	}
}

type fakeClock struct{ off atomic.Int64 }

func (f *fakeClock) now() time.Time          { return time.Now().Add(time.Duration(f.off.Load())) }
func (f *fakeClock) advance(d time.Duration) { f.off.Add(int64(d)) }

func TestPairHelloHandshake(t *testing.T) {
	r := newTestRelay(t)
	cc, ac, info := pairUp(t, r, newCode(t), testOpts())
	if cc.SessionID() == "" || cc.SessionID() != ac.SessionID() {
		t.Fatalf("session ids differ: client=%q agent=%q", cc.SessionID(), ac.SessionID())
	}
	// v2: PeerKey carries the peer's Noise msg1 (no longer an X25519 key).
	if info.Sid != cc.SessionID() || info.Ticket == "" || len(info.PeerKey) == 0 || info.Session == nil {
		t.Fatalf("bad PairedInfo: %+v", info)
	}
}

func TestWrongPairCodeFails(t *testing.T) {
	codeA, codeB := newCode(t), newCode(t)
	for codeA == codeB {
		codeB = newCode(t)
	}

	// (a) A wrong code hashes to a different pair_hash: the relay rejects
	// the pair outright with pair_not_found.
	r := newTestRelay(t)
	ctx := testCtx(t)
	agentCtx, agentCancel := context.WithCancel(context.Background())
	defer agentCancel()
	go func() {
		_, _, _ = Hello(agentCtx, HelloOptions{URL: r.URL(), Code: codeA, TTL: time.Hour, Options: testOpts()})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for r.PendingPairs() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("hello pairing slot never registered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, _, err := Pair(ctx, PairOptions{URL: r.URL(), Code: codeB, Options: testOpts()})
	if err == nil {
		t.Fatal("pair with wrong code succeeded")
	}
	var fe *FrameError
	if !errors.As(err, &fe) || fe.Code != wire.CodePairNotFound {
		t.Fatalf("want pair_not_found, got %v", err)
	}
	agentCancel()

	// (b) v2 (design.md §4.5): even with a matched pair_hash, a PSK derived
	// from the wrong code fails the Noise transcript check at msg3. A raw
	// client drives the handshake with codeB's PSK against codeA's slot; the
	// failure surfaces at Read(msg3), the client reports bye{handshake_failed}
	// and the agent's session terminates.
	r2 := newTestRelay(t)
	type hres struct {
		c   *Conn
		err error
	}
	ch := make(chan hres, 1)
	go func() {
		c, _, err := Hello(ctx, HelloOptions{URL: r2.URL(), Code: codeA, TTL: time.Hour, Options: testOpts()})
		ch <- hres{c, err}
	}()
	deadline = time.Now().Add(5 * time.Second)
	for r2.PendingPairs() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("hello pairing slot never registered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ws, err := dialWS(ctx, r2.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := writeDirect(ctx, ws, wire.Frame{
		T: wire.TypePair, V: wire.ProtocolVersion, PairHash: crypto.PairHash(codeA),
	}); err != nil {
		t.Fatal(err)
	}
	pf, err := waitFrame(ctx, ws, wire.TypePaired)
	if err != nil {
		t.Fatal(err)
	}
	var msg1 []byte
	if pf.PeerKey != "" {
		msg1, err = base64.StdEncoding.DecodeString(pf.PeerKey)
	} else {
		msg1, err = waitHS(ctx, ws, pf.Sid, wire.HSMsg1) // raced the match: forwarded live
	}
	if err != nil {
		t.Fatal(err)
	}
	psk, err := crypto.DerivePSK(codeB, pf.Sid) // wrong code, matched sid
	if err != nil {
		t.Fatal(err)
	}
	n, err := crypto.NewNoiseHandshake(false, psk, pf.Sid) // client = responder
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Read(msg1); err != nil {
		t.Fatalf("msg1 carries no PSK and must parse: %v", err)
	}
	msg2, err := n.Write()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeHS(ctx, ws, pf.Sid, wire.HSMsg2, msg2); err != nil {
		t.Fatal(err)
	}
	msg3, err := waitHS(ctx, ws, pf.Sid, wire.HSMsg3)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Read(msg3); err == nil {
		t.Fatal("msg3 with a wrong-code PSK was accepted")
	}
	if err := writeDirect(ctx, ws, wire.Frame{T: wire.TypeBye, Sid: pf.Sid, Msg: wire.ReasonHandshakeFailed}); err != nil {
		t.Fatal(err)
	}
	hr := <-ch
	if hr.err != nil {
		t.Fatalf("hello: %v", hr.err)
	}
	defer hr.c.Close()
	if _, err := hr.c.Recv(ctx); !errors.Is(err, transport.ErrClosed) {
		t.Fatalf("agent must terminate on handshake_failed bye, got %v", err)
	}

	// (c) Defense in depth: an injected session key derived from wrong-code
	// material still fails on the first data message and ends the session.
	r3 := newTestRelay(t)
	cc, ac, _ := pairUp(t, r3, codeA, testOpts())
	key, err := crypto.DerivePSK(codeB, cc.sid)
	if err != nil {
		t.Fatal(err)
	}
	badSess, err := crypto.NewSession(key, cc.sid, "client")
	if err != nil {
		t.Fatal(err)
	}
	cc.sess = badSess // in-package injection; no traffic has flowed yet
	if err := cc.Send(ctx, env(t, "first data")); err != nil {
		t.Fatalf("send: %v", err)
	}
	if _, err := ac.Recv(ctx); err == nil || !errors.Is(err, transport.ErrClosed) {
		t.Fatalf("first data decrypt must fail and end the session, got %v", err)
	}
	if _, err := ac.Recv(ctx); !errors.Is(err, transport.ErrClosed) {
		t.Fatalf("session must stay closed, got %v", err)
	}
}

func TestSendRecvRoundTrip(t *testing.T) {
	r := newTestRelay(t)
	cc, ac, _ := pairUp(t, r, newCode(t), testOpts())
	ctx := testCtx(t)
	e1 := env(t, "ping-1")
	if err := cc.Send(ctx, e1); err != nil {
		t.Fatalf("send: %v", err)
	}
	assertEnv(t, recvEnv(t, ac, 5*time.Second), e1)
	e2 := env(t, "pong-1")
	if err := ac.Send(ctx, e2); err != nil {
		t.Fatalf("send: %v", err)
	}
	assertEnv(t, recvEnv(t, cc, 5*time.Second), e2)
}

func TestLargePayloadChunked(t *testing.T) {
	r := newTestRelay(t)
	cc, ac, _ := pairUp(t, r, newCode(t), testOpts())
	ctx := testCtx(t)
	body := strings.Repeat("x", 200*1024) // 200 KB → 13 chunks of 16 KiB ciphertext
	framesBefore, msgsBefore := r.FramesSeen(), r.MsgCount()
	e := env(t, body)
	if err := cc.Send(ctx, e); err != nil {
		t.Fatalf("send: %v", err)
	}
	assertEnv(t, recvEnv(t, ac, 10*time.Second), e)
	if n := r.FramesSeen() - framesBefore; n < 13 {
		t.Fatalf("expected ≥13 data frames on the wire, saw %d", n)
	}
	if n := r.MsgCount() - msgsBefore; n != 1 {
		t.Fatalf("expected exactly 1 logical message, saw %d", n)
	}
}

func TestReorderTolerated(t *testing.T) {
	r := newTestRelay(t)
	cc, ac, _ := pairUp(t, r, newCode(t), testOpts())
	r.Reorder(true)
	ctx := testCtx(t)
	e := env(t, strings.Repeat("乱序", 25*1024)) // >100 KB, multi-chunk
	if err := cc.Send(ctx, e); err != nil {
		t.Fatalf("send: %v", err)
	}
	assertEnv(t, recvEnv(t, ac, 10*time.Second), e)
	// Small single-chunk messages still flow afterwards.
	e2 := env(t, "after-reorder")
	if err := ac.Send(ctx, e2); err != nil {
		t.Fatalf("send: %v", err)
	}
	assertEnv(t, recvEnv(t, cc, 5*time.Second), e2)
}

func TestDroppedChunkTimesOut(t *testing.T) {
	fc := &fakeClock{}
	opts := testOpts()
	opts.Now = fc.now
	opts.SweepInterval = 10 * time.Millisecond
	r := newTestRelay(t)
	cc, ac, _ := pairUp(t, r, newCode(t), opts)
	ctx := testCtx(t)

	r.DropNext(1) // drops seq 0 of the next message
	if err := cc.Send(ctx, env(t, strings.Repeat("y", 40*1024))); err != nil {
		t.Fatalf("send: %v", err)
	}
	time.Sleep(100 * time.Millisecond) // let the surviving chunks arrive
	fc.advance(wire.ReassembleTimeout + time.Second)

	// The receiver sweeps the partial message and replies err{reassembly_failed}.
	deadline := time.Now().Add(5 * time.Second)
	for cc.reassemblyErrs.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("sender never saw err{reassembly_failed}")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ac.reasm.Pending() != 0 {
		t.Fatalf("partial message not swept, pending=%d", ac.reasm.Pending())
	}
	// The incomplete message must never be delivered.
	rctx, rcancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, err := ac.Recv(rctx)
	rcancel()
	if err == nil {
		t.Fatal("partial message was delivered as complete")
	}
	// Subsequent messages are unaffected.
	e2 := env(t, "still-alive")
	if err := cc.Send(ctx, e2); err != nil {
		t.Fatalf("send after drop: %v", err)
	}
	assertEnv(t, recvEnv(t, ac, 5*time.Second), e2)
}

func TestResumeAfterKill(t *testing.T) {
	r := newTestRelay(t)
	cc, ac, _ := pairUp(t, r, newCode(t), testOpts())
	ctx := testCtx(t)
	sid := cc.SessionID()

	r.KillConn("client")
	// Wait until the client has observed the disconnect, so Send is
	// guaranteed to exercise the blocking reconnect path (a write into a
	// just-killed TCP buffer could otherwise "succeed" before the read loop
	// notices the close).
	deadline := time.Now().Add(5 * time.Second)
	for cc.connected() {
		if time.Now().After(deadline) {
			t.Fatal("client never observed the disconnect")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Agent sends while the client is detached: the relay buffers to outbox.
	e1 := env(t, "to-outbox")
	if err := ac.Send(ctx, e1); err != nil {
		t.Fatalf("agent send: %v", err)
	}
	// Client Send must block through the reconnect, not fail.
	e2 := env(t, "after-resume")
	if err := cc.Send(ctx, e2); err != nil {
		t.Fatalf("client send across reconnect: %v", err)
	}
	assertEnv(t, recvEnv(t, ac, 5*time.Second), e2)
	assertEnv(t, recvEnv(t, cc, 5*time.Second), e1) // outbox drained in order
	if cc.SessionID() != sid {
		t.Fatal("session id changed across resume")
	}
	if cc.resumes.Load() == 0 {
		t.Fatal("client never resumed")
	}
}

func TestNonceSurvivesResume(t *testing.T) {
	r := newTestRelay(t)
	cc, ac, _ := pairUp(t, r, newCode(t), testOpts())
	ctx := testCtx(t)
	roundTrip := func(tag string) {
		t.Helper()
		e := env(t, tag)
		if err := cc.Send(ctx, e); err != nil {
			t.Fatalf("send %s: %v", tag, err)
		}
		assertEnv(t, recvEnv(t, ac, 5*time.Second), e)
		e2 := env(t, "ack-"+tag)
		if err := ac.Send(ctx, e2); err != nil {
			t.Fatalf("send ack %s: %v", tag, err)
		}
		assertEnv(t, recvEnv(t, cc, 5*time.Second), e2)
	}
	roundTrip("pre-1")
	roundTrip("pre-2")
	r.KillConn("agent")
	r.KillConn("client")
	deadline := time.Now().Add(5 * time.Second)
	for cc.resumes.Load() == 0 || ac.resumes.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("both sides never resumed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// If either nonce counter had been reset on resume, Open would reject
	// these messages (replay/out-of-order) and Recv would fail.
	roundTrip("post-1")
	roundTrip("post-2")
	roundTrip("post-3")
}

func TestBackoffJitter(t *testing.T) {
	nominal := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 30 * time.Second, 30 * time.Second,
	}
	prevMax := time.Duration(0)
	for i, nom := range nominal {
		lo := time.Duration(float64(nom) * 0.8)
		hi := time.Duration(float64(nom) * 1.2)
		minS, maxS := hi, lo
		for s := 0; s < 100; s++ {
			d := backoff(i)
			if d < lo || d > hi {
				t.Fatalf("attempt %d sample %v outside ±20%% of %v", i, d, nom)
			}
			if d < minS {
				minS = d
			}
			if d > maxS {
				maxS = d
			}
		}
		if i > 0 && nom > nominal[i-1] && minS <= prevMax {
			t.Fatalf("attempt %d band [%v,%v] not above previous max %v", i, minS, maxS, prevMax)
		}
		prevMax = maxS
	}
}

func TestProxyEnvHonored(t *testing.T) {
	if os.Getenv("TETHER_WSS_PROXY_CHILD") != "1" {
		// http.ProxyFromEnvironment caches the environment once per process,
		// so the assertion runs in a child test process: it neither pollutes
		// nor is polluted by other tests' proxy settings, regardless of order.
		cmd := exec.Command(os.Args[0], "-test.run=^TestProxyEnvHonored$", "-test.count=1", "-test.timeout=30s")
		cmd.Env = append(os.Environ(), "TETHER_WSS_PROXY_CHILD=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("proxy child test failed: %v\n%s", err, out)
		}
		return
	}

	r := newTestRelay(t)
	var hits atomic.Int64
	proxy := httptest.NewServer(proxyForwardHandler(r.URL(), &hits))
	t.Cleanup(proxy.Close)
	// coder/websocket rewrites ws:// to http:// for the handshake request,
	// so HTTP_PROXY is the applicable variable; set both to be explicit.
	os.Setenv("HTTP_PROXY", proxy.URL)
	os.Setenv("HTTPS_PROXY", proxy.URL)
	os.Setenv("NO_PROXY", "")
	os.Setenv("no_proxy", "")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// ProxyFromEnvironment bypasses loopback targets, so use a non-loopback
	// host; the accounting proxy forwards to the real stub regardless of Host.
	// If the proxy were ignored, this dial would fail to resolve the fake host.
	ws, err := dialWS(ctx, "ws://tether-proxy-test.invalid:1/")
	if err != nil {
		t.Fatalf("dial through proxy: %v", err)
	}
	ws.CloseNow()
	if hits.Load() == 0 {
		t.Fatal("connection did not go through the accounting proxy")
	}
}

// proxyForwardHandler is a minimal HTTP forward proxy: it counts requests,
// then tunnels the (absolute-form) handshake request to the real stub and
// pipes bytes both ways.
func proxyForwardHandler(target string, hits *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		u, err := url.Parse(target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		dst, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			dst.Close()
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		src, buf, err := hj.Hijack()
		if err != nil {
			dst.Close()
			return
		}
		if err := req.Write(dst); err != nil {
			src.Close()
			dst.Close()
			return
		}
		done := make(chan struct{}, 2)
		go func() { io.Copy(dst, buf); done <- struct{}{} }()
		go func() { io.Copy(src, dst); done <- struct{}{} }()
		<-done
		src.Close()
		dst.Close()
	})
}

func TestCloseSendsBye(t *testing.T) {
	r := newTestRelay(t)
	cc, ac, _ := pairUp(t, r, newCode(t), testOpts())
	ctx := testCtx(t)
	if err := cc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.ByesSeen() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("relay never received bye")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The peer learns about the bye immediately instead of waiting a timeout.
	if _, err := ac.Recv(ctx); !errors.Is(err, transport.ErrClosed) {
		t.Fatalf("peer should be closed after bye, got %v", err)
	}
	if err := cc.Send(ctx, env(t, "x")); !errors.Is(err, transport.ErrClosed) {
		t.Fatalf("send after close should be ErrClosed, got %v", err)
	}
}
