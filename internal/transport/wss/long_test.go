package wss

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// The long-lived reconnect schedule must stay bounded and jittered so a
// flapping link never resonates with the relay's per-IP quota window
// (task 1.4, requirement 3.6).
func TestLongBackoffCappedAndJittered(t *testing.T) {
	nominal := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 32 * time.Second, longBackoffCap, longBackoffCap,
	}
	for i, nom := range nominal {
		lo := time.Duration(float64(nom) * 0.75)
		hi := time.Duration(float64(nom) * 1.25)
		sawCap := false
		for s := 0; s < 200; s++ {
			d := longBackoff(i)
			if d < lo || d > hi {
				t.Fatalf("attempt %d sample %v outside ±25%% of %v", i, d, nom)
			}
			if d >= longBackoffCap {
				sawCap = true
			}
		}
		if i >= 6 && !sawCap {
			t.Fatalf("attempt %d never reached the cap %v", i, longBackoffCap)
		}
	}
	// A deep attempt must never exceed cap*1.25.
	for s := 0; s < 200; s++ {
		if d := longBackoff(64); d > time.Duration(float64(longBackoffCap)*1.25) {
			t.Fatalf("longBackoff(64)=%v exceeds the cap", d)
		}
	}
}

// noteQuota arms at least the configured cooldown so resumeLoop never retries
// inside the relay's quota window.
func TestNoteQuotaArmsCooldown(t *testing.T) {
	sess, err := crypto.NewSession(make([]byte, crypto.SessionKeyBytes), "sid", "agent")
	if err != nil {
		t.Fatal(err)
	}
	c := newConn("ws://127.0.0.1:1/ws", "agent", "sid", "tk", sess, Options{
		Long:          true,
		QuotaCooldown: 30 * time.Second,
		Backoff:       func(int) time.Duration { return time.Hour },
	})
	t.Cleanup(func() { c.Close() })
	c.noteQuota()
	got := time.Duration(c.quotaWait.Load())
	if got < 30*time.Second {
		t.Fatalf("quotaWait=%v, want >= the 30s cooldown", got)
	}
	if got > 36*time.Second {
		t.Fatalf("quotaWait=%v, want <= cooldown + 20%% jitter", got)
	}
}

// errRelay answers every connection with one err frame and then hangs up;
// it also counts how many times the client dialled back in.
func errRelay(t *testing.T, code string) (string, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		b, err := wire.Encode(wire.Frame{T: wire.TypeErr, Code: code, Msg: "test"})
		if err != nil {
			return
		}
		_ = ws.Write(ctx, websocket.MessageText, b)
		time.Sleep(300 * time.Millisecond)
	}))
	t.Cleanup(srv.Close)
	return strings.Replace(srv.URL, "http://", "ws://", 1), &hits
}

func newErrConn(t *testing.T, url string, long bool) *Conn {
	t.Helper()
	sess, err := crypto.NewSession(make([]byte, crypto.SessionKeyBytes), "sid", "agent")
	if err != nil {
		t.Fatal(err)
	}
	c := newConn(url, "agent", "sid", "tk", sess, Options{
		Long:          long,
		QuotaCooldown: 20 * time.Millisecond,
		SweepInterval: 20 * time.Millisecond,
		Backoff:       func(int) time.Duration { return 10 * time.Millisecond },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, err := dialWS(ctx, url)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c.startEpoch(ws)
	t.Cleanup(func() { c.Close() })
	return c
}

// A long-lived connection must survive unauthenticated: the session is kept
// and only the reconnect is delayed (requirement 3.6).
func TestLongUnauthenticatedKeepsSession(t *testing.T) {
	url, hits := errRelay(t, wire.CodeUnauthenticated)
	c := newErrConn(t, url, true)
	deadline := time.Now().Add(3 * time.Second)
	for hits.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c.isClosed() {
		t.Fatal("long connection was permanently closed on unauthenticated")
	}
	if hits.Load() < 2 {
		t.Fatalf("long connection never reconnected (dials=%d)", hits.Load())
	}
	if !c.Long() {
		t.Fatal("Conn.Long()=false for a long-lived connection")
	}
}

// A temporary connection keeps the historical behaviour: unauthenticated
// closes the session for good.
func TestTemporaryUnauthenticatedCloses(t *testing.T) {
	url, _ := errRelay(t, wire.CodeUnauthenticated)
	c := newErrConn(t, url, false)
	deadline := time.Now().Add(3 * time.Second)
	for !c.isClosed() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !c.isClosed() {
		t.Fatal("temporary connection must close permanently on unauthenticated")
	}
	if _, err := c.Recv(context.Background()); !errors.Is(err, transport.ErrClosed) {
		t.Fatalf("Recv err=%v, want transport.ErrClosed", err)
	}
}

// session_not_found stays permanent for both modes and additionally tells a
// long-lived owner that re-pairing is the only way forward (requirement 3.5).
func TestSessionNotFoundRequiresRePair(t *testing.T) {
	for _, long := range []bool{true, false} {
		url, _ := errRelay(t, wire.CodeSessionNotFound)
		c := newErrConn(t, url, long)
		deadline := time.Now().Add(3 * time.Second)
		for !c.isClosed() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !c.isClosed() {
			t.Fatalf("long=%v: session_not_found must close permanently", long)
		}
		err := c.closedErr()
		if !errors.Is(err, transport.ErrClosed) {
			t.Fatalf("long=%v: closedErr=%v, want transport.ErrClosed", long, err)
		}
		if !errors.Is(err, ErrRePairRequired) {
			t.Fatalf("long=%v: closedErr=%v, want wss.ErrRePairRequired", long, err)
		}
	}
}
