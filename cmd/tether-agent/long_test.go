package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/agentcore"
	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/term"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/transport/wss"
	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// shrinkDelays makes every re-pair / quota wait milliseconds long so the
// loop tests finish immediately. No relay is contacted by these tests.
func shrinkDelays(t *testing.T) {
	t.Helper()
	base, capd, jit, quota := rePairBase, rePairCap, rePairJitter, quotaWindow
	rePairBase, rePairCap, rePairJitter, quotaWindow = time.Millisecond, 4*time.Millisecond, 0.2, 5*time.Millisecond
	t.Cleanup(func() { rePairBase, rePairCap, rePairJitter, quotaWindow = base, capd, jit, quota })
}

// captureTerm redirects the agent console writers into a buffer.
func captureTerm(t *testing.T) *strings.Builder {
	t.Helper()
	var sb strings.Builder
	out, errw := term.Out, term.Err
	term.Out, term.Err = &sb, &sb
	t.Cleanup(func() { term.Out, term.Err = out, errw })
	return &sb
}

// fakeConn is a transport that is never actually used: the injected
// runAgent replaces the real Agent entirely.
type fakeConn struct{ sid string }

func (f *fakeConn) Send(context.Context, transport.Envelope) error { return nil }
func (f *fakeConn) Recv(context.Context) (transport.Envelope, error) {
	return transport.Envelope{}, transport.ErrClosed
}
func (f *fakeConn) SessionID() string { return f.sid }
func (f *fakeConn) Close() error      { return nil }

// longEchoConn additionally reports the relay's echoed mode.
type longEchoConn struct {
	fakeConn
	long bool
}

func (l *longEchoConn) Long() bool { return l.long }

func longFlags() agentFlags {
	return agentFlags{
		relay:   "ws://127.0.0.1:1/ws",
		mode:    "shell",
		ttl:     time.Hour,
		idle:    time.Minute,
		pairTTL: time.Minute,
		long:    true,
	}
}

func noProbe(context.Context, caps.Options) caps.Capabilities { return caps.Capabilities{} }

// A permanent relay rejection must re-pair with a fresh code instead of
// ending the process (requirement 3.5).
func TestLongRePairsOnPermanentRejection(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	shrinkDelays(t)
	var pairs, runs atomic.Int32
	var sawLong atomic.Bool
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, long bool) (transport.Transport, wss.PairedInfo, error) {
			if !long {
				t.Error("pair called without -long")
			}
			n := pairs.Add(1)
			return &longEchoConn{fakeConn{sid: fmt.Sprintf("sid%d", n)}, true},
				wss.PairedInfo{Sid: fmt.Sprintf("sid%d", n), Long: true}, nil
		},
		probe: noProbe,
		runAgent: func(_ context.Context, _ transport.Transport, _ wss.PairedInfo, _ caps.Capabilities, _ agentFlags, long bool, _ *agentcore.Audit) (string, error) {
			if long {
				sawLong.Store(true)
			}
			if runs.Add(1) < 3 {
				return "session_closed", fmt.Errorf("%w: %w: resume rejected (session_not_found)",
					transport.ErrClosed, wss.ErrRePairRequired)
			}
			return "peer_bye", nil
		},
	}
	if err := sessionLoop(context.Background(), longFlags(), d); err != nil {
		t.Fatalf("sessionLoop: %v", err)
	}
	if got := pairs.Load(); got != 3 {
		t.Fatalf("paired %d times, want 3", got)
	}
	if !sawLong.Load() {
		t.Fatal("agent never ran in long mode")
	}
}

// A relay that does not echo `long` downgrades the session to temporary
// behaviour and says so exactly once (requirement 3.5, design §wire).
func TestLongDowngradeWhenRelayDoesNotEcho(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	shrinkDelays(t)
	out := captureTerm(t)
	var runs atomic.Int32
	var longSeen atomic.Bool
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, _ bool) (transport.Transport, wss.PairedInfo, error) {
			return &longEchoConn{fakeConn{sid: "sid"}, false}, wss.PairedInfo{Sid: "sid", Long: false}, nil
		},
		probe: noProbe,
		runAgent: func(_ context.Context, _ transport.Transport, _ wss.PairedInfo, c caps.Capabilities, _ agentFlags, long bool, _ *agentcore.Audit) (string, error) {
			longSeen.Store(long)
			if c.Long {
				t.Error("caps.Long=true although the relay did not echo long")
			}
			if runs.Add(1) == 1 {
				return "session_closed", fmt.Errorf("%w: %w", transport.ErrClosed, wss.ErrRePairRequired)
			}
			return "peer_bye", nil
		},
	}
	if err := sessionLoop(context.Background(), longFlags(), d); err != nil {
		t.Fatalf("sessionLoop: %v", err)
	}
	if longSeen.Load() {
		t.Fatal("agent ran in long mode although the relay did not echo long")
	}
	if n := strings.Count(out.String(), "relay 不支持长期租约或会话已失效"); n == 0 {
		t.Fatalf("downgrade notice missing from output:\n%s", out.String())
	}
}

// An intentional peer bye must end a long session, never re-pair
// (requirement 3.8).
func TestLongStopsOnPeerBye(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	shrinkDelays(t)
	var pairs atomic.Int32
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, _ bool) (transport.Transport, wss.PairedInfo, error) {
			pairs.Add(1)
			return &fakeConn{sid: "sid"}, wss.PairedInfo{Sid: "sid", Long: true}, nil
		},
		probe: noProbe,
		runAgent: func(context.Context, transport.Transport, wss.PairedInfo, caps.Capabilities, agentFlags, bool, *agentcore.Audit) (string, error) {
			return "session_closed", fmt.Errorf("%w: %w: closed", transport.ErrClosed, wss.ErrPeerBye)
		},
	}
	if err := sessionLoop(context.Background(), longFlags(), d); err != nil {
		t.Fatalf("sessionLoop: %v", err)
	}
	if got := pairs.Load(); got != 1 {
		t.Fatalf("paired %d times after a peer bye, want 1", got)
	}
}

// Cancelling the context (user stop) must end the process without re-pairing.
func TestLongStopsOnContextCancel(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	shrinkDelays(t)
	ctx, cancel := context.WithCancel(context.Background())
	var pairs atomic.Int32
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, _ bool) (transport.Transport, wss.PairedInfo, error) {
			pairs.Add(1)
			return &fakeConn{sid: "sid"}, wss.PairedInfo{Sid: "sid", Long: true}, nil
		},
		probe: noProbe,
		runAgent: func(context.Context, transport.Transport, wss.PairedInfo, caps.Capabilities, agentFlags, bool, *agentcore.Audit) (string, error) {
			cancel()
			return "interrupted", nil
		},
	}
	if err := sessionLoop(ctx, longFlags(), d); err != nil {
		t.Fatalf("sessionLoop: %v", err)
	}
	if got := pairs.Load(); got != 1 {
		t.Fatalf("paired %d times after cancellation, want 1", got)
	}
}

// A pairing failure in long mode must back off and retry instead of exiting
// (requirement 3.6).
func TestLongRetriesPairingFailure(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	shrinkDelays(t)
	var pairs, runs atomic.Int32
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, _ bool) (transport.Transport, wss.PairedInfo, error) {
			if pairs.Add(1) <= 2 {
				return nil, wss.PairedInfo{}, &wss.FrameError{Code: wire.CodeRateLimited, Msg: "quota"}
			}
			return &fakeConn{sid: "sid"}, wss.PairedInfo{Sid: "sid", Long: true}, nil
		},
		probe: noProbe,
		runAgent: func(context.Context, transport.Transport, wss.PairedInfo, caps.Capabilities, agentFlags, bool, *agentcore.Audit) (string, error) {
			runs.Add(1)
			return "peer_bye", nil
		},
	}
	if err := sessionLoop(context.Background(), longFlags(), d); err != nil {
		t.Fatalf("sessionLoop: %v", err)
	}
	if got := pairs.Load(); got != 3 {
		t.Fatalf("pair attempts=%d, want 3", got)
	}
	if runs.Load() != 1 {
		t.Fatalf("agent runs=%d, want 1", runs.Load())
	}
}

// A temporary session still ends on an ordinary local transport failure.
func TestTemporarySessionDoesNotRePairOnLocalExit(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	shrinkDelays(t)
	var pairs atomic.Int32
	fl := longFlags()
	fl.long = false
	want := errors.New("boom")
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, _ bool) (transport.Transport, wss.PairedInfo, error) {
			pairs.Add(1)
			return &fakeConn{sid: "sid"}, wss.PairedInfo{Sid: "sid"}, nil
		},
		probe: noProbe,
		runAgent: func(context.Context, transport.Transport, wss.PairedInfo, caps.Capabilities, agentFlags, bool, *agentcore.Audit) (string, error) {
			return "transport_error", want
		},
	}
	if err := sessionLoop(context.Background(), fl, d); !errors.Is(err, want) {
		t.Fatalf("sessionLoop err=%v, want %v", err, want)
	}
	if got := pairs.Load(); got != 1 {
		t.Fatalf("paired %d times, want 1", got)
	}
}

// A relay-lost temporary session re-pairs instead of disappearing. Pairing
// failures during that repair also retry; the second session still ends on bye.
func TestTemporarySessionRePairsWhenRelayRecordIsLost(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	shrinkDelays(t)
	var pairs, runs atomic.Int32
	fl := longFlags()
	fl.long = false
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, long bool) (transport.Transport, wss.PairedInfo, error) {
			if long {
				t.Error("temporary repair called pair with long=true")
			}
			if pairs.Add(1) == 2 {
				return nil, wss.PairedInfo{}, errors.New("relay unavailable")
			}
			return &fakeConn{sid: fmt.Sprintf("sid%d", pairs.Load())}, wss.PairedInfo{}, nil
		},
		probe: noProbe,
		runAgent: func(context.Context, transport.Transport, wss.PairedInfo, caps.Capabilities, agentFlags, bool, *agentcore.Audit) (string, error) {
			if runs.Add(1) == 1 {
				return "session_closed", fmt.Errorf("%w: %w", transport.ErrClosed, wss.ErrRePairRequired)
			}
			return "peer_bye", nil
		},
	}
	if err := sessionLoop(context.Background(), fl, d); err != nil {
		t.Fatalf("sessionLoop: %v", err)
	}
	if got := pairs.Load(); got != 3 {
		t.Fatalf("pair attempts=%d, want 3 (initial + failed repair + repair)", got)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("agent runs=%d, want 2", got)
	}
}

// Relay repair must not change the existing temporary lifecycle: natural TTL
// expiry ends the process without another pairing.
func TestTemporarySessionTTLExpiryDoesNotRePair(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	var pairs atomic.Int32
	fl := longFlags()
	fl.long = false
	d := sessionDeps{
		pair: func(_ context.Context, _ string, _, _ time.Duration, _ string, _ bool) (transport.Transport, wss.PairedInfo, error) {
			pairs.Add(1)
			return &fakeConn{sid: "sid"}, wss.PairedInfo{}, nil
		},
		probe: noProbe,
		runAgent: func(context.Context, transport.Transport, wss.PairedInfo, caps.Capabilities, agentFlags, bool, *agentcore.Audit) (string, error) {
			return "ttl_expired", nil
		},
	}
	if err := sessionLoop(context.Background(), fl, d); err != nil {
		t.Fatalf("sessionLoop: %v", err)
	}
	if got := pairs.Load(); got != 1 {
		t.Fatalf("paired %d times after TTL expiry, want 1", got)
	}
}

// hello must carry the optional `long` field when the agent asks for a
// long-lived session (requirement 4.1).
func TestHelloCarriesLong(t *testing.T) {
	for _, long := range []bool{true, false} {
		got := make(chan wire.Frame, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			f, err := wire.Decode(b)
			if err != nil {
				return
			}
			select {
			case got <- f:
			default:
			}
			ws.CloseNow() // never answer: Hello must fail
		}))
		url := strings.Replace(srv.URL, "http://", "ws://", 1)
		code, err := crypto.NewPairCode()
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if _, _, err := wss.Hello(ctx, wss.HelloOptions{
			URL: url, Code: code, TTL: time.Hour,
			Options: wss.Options{Long: long},
		}); err == nil {
			cancel()
			srv.Close()
			t.Fatal("hello against a silent relay must fail")
		}
		cancel()
		f := <-got
		srv.Close()
		if f.T != wire.TypeHello {
			t.Fatalf("first frame t=%q, want hello", f.T)
		}
		if f.Long != long {
			t.Fatalf("hello.long=%v, want %v", f.Long, long)
		}
		if f.V != wire.ProtocolVersion {
			t.Fatalf("hello.v=%d, want %d (protocol version must stay v3)", f.V, wire.ProtocolVersion)
		}
	}
}
