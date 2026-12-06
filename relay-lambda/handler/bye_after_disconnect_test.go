package main

// D-18: API Gateway can deliver $disconnect before a bye frame the endpoint
// already sent. The connection record must survive long enough for that bye to
// close the session, without letting a late $disconnect detach a side that has
// already resumed on another connection.

import (
	"context"
	"errors"
	"testing"

	"github.com/aceaura/tether/internal/wire"
	relay "github.com/aceaura/tether/relay-lambda/store"
)

func TestByeAfterDisconnectClosesSession(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)

	doHandle(t, r, wsEvent("$disconnect", fx.clientConn, fx.ip, ""))
	if _, err := s.GetSession(ctx, fx.sid); err != nil {
		t.Fatalf("session must survive $disconnect for resume: %v", err)
	}

	sendFrame(t, r, fx.clientConn, fx.ip, wire.Frame{T: wire.TypeBye, Msg: "controller done"})
	if code := m.lastErrCode(fx.clientConn); code != "" {
		t.Fatalf("late bye must not be rejected: err=%q", code)
	}
	if _, err := s.GetSession(ctx, fx.sid); !errors.Is(err, relay.ErrNoSession) {
		t.Fatalf("late bye must close the session: %v", err)
	}
	if _, ok := m.firstOfType(fx.agentConn, wire.TypeBye); !ok {
		t.Fatal("late bye must be forwarded to the agent")
	}
}

func TestLateDisconnectDoesNotDetachResumedSide(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)

	doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))
	newConn := "c-" + rid()
	connect(t, r, newConn, fx.ip)
	sendFrame(t, r, newConn, fx.ip, wire.Frame{
		T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: fx.tkAgent,
	})
	if _, ok := m.firstOfType(newConn, wire.TypeResumed); !ok {
		t.Fatalf("resume rejected (err=%q)", m.lastErrCode(newConn))
	}

	// A retried / late $disconnect for the old connection must not touch the
	// side that already resumed on newConn.
	doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))
	si, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.AgentConn != newConn {
		t.Fatalf("late $disconnect detached the resumed side: agent_conn=%q", si.AgentConn)
	}
	if si.State != relay.StateActive {
		t.Fatalf("late $disconnect changed state to %q, want %q", si.State, relay.StateActive)
	}
}

func TestDisconnectKeepsAuthWindowForUnauthedConn(t *testing.T) {
	s, _, r := newTestRouter(t)
	ctx := context.Background()
	conn := "c-" + rid()
	connect(t, r, conn, randIP())

	doHandle(t, r, wsEvent("$disconnect", conn, "10.9.9.9", ""))
	if _, err := s.GetConn(ctx, conn); !errors.Is(err, relay.ErrNoConn) {
		t.Fatalf("unauthed connection must be deleted on $disconnect: %v", err)
	}
}
