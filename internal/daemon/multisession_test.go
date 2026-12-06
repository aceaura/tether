package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/agentcore"
	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/transport/stub"
	"github.com/aceaura/tether/internal/transport/wss"
	"github.com/aceaura/tether/internal/wire"
)

// fakeTransport is a no-op transport.Transport so pool/session unit tests can
// exercise Close / Remove without a relay.
type fakeTransport struct {
	sid    string
	closed bool
}

func (f *fakeTransport) Send(context.Context, transport.Envelope) error { return nil }
func (f *fakeTransport) Recv(context.Context) (transport.Envelope, error) {
	return transport.Envelope{}, transport.ErrClosed
}
func (f *fakeTransport) SessionID() string { return f.sid }
func (f *fakeTransport) Close() error      { f.closed = true; return nil }

// newTestSession builds a pool-ready session with a fake transport.
func newTestSession(name, sid string) *Session {
	rctx, cancel := context.WithCancel(context.Background())
	return &Session{
		tr:         &fakeTransport{sid: sid},
		sid:        sid,
		name:       name,
		queue:      NewQueue(MaxQueueDepth),
		recvCtx:    rctx,
		recvCancel: cancel,
		done:       make(chan struct{}),
	}
}

// TestSessionAuditPathDerivesFromSID pins the per-session audit path layout
// (multi-session-desktop requirement 5.1).
func TestSessionAuditPathDerivesFromSID(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	got := SessionAuditPath("abcd1234efgh5678")
	want := filepath.Join(config.Home(), "client-audit-abcd1234.log")
	if got != want {
		t.Fatalf("SessionAuditPath = %q, want %q", got, want)
	}
	if p := SessionAuditPath("short"); p != filepath.Join(config.Home(), "client-audit-short.log") {
		t.Fatalf("short sid path = %q", p)
	}
	if p := SessionAuditPath(""); p != filepath.Join(config.Home(), "client-audit-unknown.log") {
		t.Fatalf("empty sid path = %q", p)
	}
}

// TestSessionAuditFilesAreIsolated asserts two concurrent control sessions
// write two distinct audit files and that the daemon-level file only carries
// daemon events (requirement 5.1).
func TestSessionAuditFilesAreIsolated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TETHER_HOME", home)
	r := stub.NewRelay(t)
	codeA := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	a := connectSession(t, c, codeA, "alpha", r.URL())

	codeB := startAgent(t, r)
	b := connectSession(t, c, codeB, "beta", r.URL())
	if a.SID == b.SID {
		t.Fatalf("two sessions must have distinct sids, both %q", a.SID)
	}

	if _, err := execAs(c, "alpha", "test"); err != nil {
		t.Fatalf("exec alpha: %v", err)
	}
	if _, err := execAs(c, "beta", "test"); err != nil {
		t.Fatalf("exec beta: %v", err)
	}

	for _, tc := range []struct {
		name, sid, other string
	}{
		{"alpha", a.SID, b.SID},
		{"beta", b.SID, a.SID},
	} {
		path := SessionAuditPath(tc.sid)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: read %s: %v", tc.name, path, err)
		}
		body := string(raw)
		if !strings.Contains(body, "START sid="+tc.sid) {
			t.Fatalf("%s audit has no START for its own sid:\n%s", tc.name, body)
		}
		if !strings.Contains(body, "SEND cmd") || !strings.Contains(body, "RECV res") {
			t.Fatalf("%s audit must carry its own SEND/RECV lines:\n%s", tc.name, body)
		}
		if strings.Contains(body, tc.other) {
			t.Fatalf("%s audit leaked the other session's sid %q:\n%s", tc.name, tc.other, body)
		}
	}

	daemonRaw, err := os.ReadFile(config.ClientAuditPath())
	if err != nil {
		t.Fatalf("daemon-level audit missing: %v", err)
	}
	daemonBody := string(daemonRaw)
	for _, sid := range []string{a.SID, b.SID} {
		if !strings.Contains(daemonBody, "CONNECT sid="+sid) {
			t.Fatalf("daemon audit must record CONNECT for %s:\n%s", sid, daemonBody)
		}
	}
	if strings.Contains(daemonBody, "SEND cmd") || strings.Contains(daemonBody, "RECV res") {
		t.Fatalf("session traffic must not land in the daemon-level audit:\n%s", daemonBody)
	}

	// Closing a session closes its own audit file: the file can then be
	// removed even on Windows (an open handle would block it).
	ctx, cancel := context.WithTimeout(context.Background(), RPCTimeout)
	defer cancel()
	var closed struct {
		Closed []string `json:"closed"`
	}
	if err := c.Call(ctx, "disconnect", map[string]any{"all": true}, &closed); err != nil {
		t.Fatalf("disconnect --all: %v", err)
	}
	for _, sid := range []string{a.SID, b.SID} {
		if err := os.Remove(SessionAuditPath(sid)); err != nil {
			t.Fatalf("session audit for %s still open after close: %v", sid, err)
		}
	}
}

// TestSessionLongReportsNoExpiry asserts a long-lived agent session surfaces
// long=true and ttl_left_sec=-1 in ls --json and status (requirement 5.2).
func TestSessionLongReportsNoExpiry(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code, _ := startAgentOpt(t, r, func(o *agentcore.Options) { o.Long = true })
	c := startDaemon(t, Options{WSS: fastOpts()})
	info := connectSession(t, c, code, "lab", r.URL())
	if !info.Long {
		t.Fatalf("connect must report the agent's long mode: %+v", info)
	}
	if info.TTLLeftS != -1 {
		t.Fatalf("long session ttl_left_sec = %d, want -1", info.TTLLeftS)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var st struct {
		State    string `json:"state"`
		Long     bool   `json:"long"`
		TTLLeftS int64  `json:"ttl_left_sec"`
	}
	if err := c.Call(ctx, "status", map[string]string{"target": "lab"}, &st); err != nil {
		t.Fatalf("status: %v", err)
	}
	if !st.Long || st.TTLLeftS != -1 {
		t.Fatalf("status must report long/no-expiry: %+v", st)
	}

	// The raw ls --json object shape, so the field names the harness reads
	// cannot drift silently.
	var raw struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := c.Call(ctx, "ls", nil, &raw); err != nil {
		t.Fatalf("ls: %v", err)
	}
	if len(raw.Sessions) != 1 {
		t.Fatalf("ls returned %d sessions", len(raw.Sessions))
	}
	s := raw.Sessions[0]
	if v, ok := s["long"].(bool); !ok || !v {
		t.Fatalf(`ls --json must carry "long": true, got %#v`, s["long"])
	}
	if v, ok := s["ttl_left_sec"].(float64); !ok || v != -1 {
		t.Fatalf(`ls --json must carry "ttl_left_sec": -1, got %#v`, s["ttl_left_sec"])
	}
	if _, ok := s["invalid"]; !ok {
		t.Fatalf(`ls --json must always carry "invalid", got %v`, s)
	}
}

// TestShortSessionKeepsTTL is the regression guard for the temporary mode.
func TestShortSessionKeepsTTL(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	info := connectSession(t, c, code, "lab", r.URL())
	if info.Long {
		t.Fatalf("short session must not report long: %+v", info)
	}
	if info.TTLLeftS <= 0 {
		t.Fatalf("short session must keep a positive ttl_left_sec, got %d", info.TTLLeftS)
	}
}

func TestInvalidReasonFor(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"resume session_not_found", fmt.Errorf("%w: resume rejected (%s), re-pair required", transport.ErrClosed, wire.CodeSessionNotFound), wire.CodeSessionNotFound},
		{"resume bad_ticket", fmt.Errorf("%w: resume rejected (%s), re-pair required", transport.ErrClosed, wire.CodeBadTicket), wire.CodeBadTicket},
		{"relay err frame", fmt.Errorf("%w: relay error %s: gone", transport.ErrClosed, wire.CodeSessionNotFound), wire.CodeSessionNotFound},
		{"peer bye", fmt.Errorf("%w: peer sent bye: bye", transport.ErrClosed), ""},
		{"plain closed", transport.ErrClosed, ""},
		{"decrypt failure", fmt.Errorf("%w: data decrypt failed", transport.ErrClosed), ""},
		{"nil", nil, ""},
	}
	for _, tc := range cases {
		if got := invalidReasonFor(tc.err); got != tc.want {
			t.Errorf("%s: invalidReasonFor = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestInvalidSessionStaysInPool asserts an invalidated session is retained
// with its reason and is still removable explicitly (requirement 5.3).
func TestInvalidSessionStaysInPool(t *testing.T) {
	p := NewPool()
	s := newTestSession("lab", "abcd1234efgh5678")
	if _, err := p.Add(s); err != nil {
		t.Fatal(err)
	}
	s.markInvalidated(wire.CodeSessionNotFound)

	list := p.List()
	if len(list) != 1 {
		t.Fatalf("invalidated session must stay in the pool, got %d entries", len(list))
	}
	got := list[0]
	if !got.Invalid || got.InvalidReason != wire.CodeSessionNotFound {
		t.Fatalf("invalid fields: %+v", got)
	}
	if got.State != "OFFLINE" {
		t.Fatalf("invalidated session state = %q, want OFFLINE", got.State)
	}
	if _, err := p.Resolve("lab"); err != nil {
		t.Fatalf("invalid session must still resolve by alias: %v", err)
	}
	if _, err := p.Resolve("abcd1234"); err != nil {
		t.Fatalf("invalid session must still resolve by sid handle: %v", err)
	}
	if err := p.Remove("lab"); err != nil {
		t.Fatalf("disconnect must still remove an invalid session: %v", err)
	}
	if p.Len() != 0 {
		t.Fatalf("pool must be empty after explicit removal, got %d", p.Len())
	}
	if !s.tr.(*fakeTransport).closed {
		t.Fatal("removal must close the transport")
	}
}

// TestInvalidSessionEndToEnd drives the real path: the relay record disappears
// while the daemon is detached, the next resume is permanently rejected, and
// the session must be listed as invalid instead of vanishing (requirement 5.3).
func TestInvalidSessionEndToEnd(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code, stopAgent := startAgentOpt(t, r, nil)
	// A slow first resume attempt leaves a window in which the agent's bye
	// deletes the relay session record.
	slow := wss.Options{
		Backoff:       func(int) time.Duration { return 2 * time.Second },
		SweepInterval: 20 * time.Millisecond,
	}
	c := startDaemon(t, Options{WSS: slow})
	connectSession(t, c, code, "lab", r.URL())

	r.KillConn("client")
	stopAgent() // agent sends bye: the relay drops the session record

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Sessions []SessionInfo `json:"sessions"`
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if err := c.Call(ctx, "ls", nil, &out); err != nil {
			t.Fatalf("ls: %v", err)
		}
		if len(out.Sessions) == 1 && out.Sessions[0].Invalid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session was never marked invalid (or vanished): %+v", out.Sessions)
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := out.Sessions[0]
	if got.InvalidReason != wire.CodeSessionNotFound {
		t.Fatalf("invalid_reason = %q, want %q", got.InvalidReason, wire.CodeSessionNotFound)
	}
	if got.Name != "lab" {
		t.Fatalf("invalid session must keep its alias: %+v", got)
	}

	// It is still explicitly removable.
	var closed struct {
		Closed []string `json:"closed"`
	}
	if err := c.Call(ctx, "disconnect", map[string]string{"target": "lab"}, &closed); err != nil {
		t.Fatalf("disconnect invalid session: %v", err)
	}
	if len(closed.Closed) != 1 || closed.Closed[0] != "lab" {
		t.Fatalf("disconnect result: %+v", closed)
	}
	if err := c.Call(ctx, "ls", nil, &out); err != nil {
		t.Fatalf("ls after disconnect: %v", err)
	}
	if len(out.Sessions) != 0 {
		t.Fatalf("pool must be empty after disconnect, got %+v", out.Sessions)
	}
}

// TestInfoCarriesSessionFlags asserts the info RPC keeps the manifest fields
// and adds the session-level flags (requirement 3.7).
func TestInfoCarriesSessionFlags(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code, _ := startAgentOpt(t, r, func(o *agentcore.Options) { o.Long = true })
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var raw map[string]any
	if err := c.Call(ctx, "info", map[string]string{"target": "lab"}, &raw); err != nil {
		t.Fatalf("info: %v", err)
	}
	if v, ok := raw["long"].(bool); !ok || !v {
		t.Fatalf(`info must carry "long": true, got %#v`, raw["long"])
	}
	if _, ok := raw["hostname"]; !ok {
		t.Fatalf("info must still carry the flattened manifest fields: %v", raw)
	}
	if _, ok := raw["invalid"]; !ok {
		t.Fatalf(`info must carry "invalid": %v`, raw)
	}
}

// TestTargetDisciplineUnchanged pins alias > sid-handle resolution and the
// ambiguity / empty-pool errors under multiple sessions (requirement 5.4).
func TestTargetDisciplineUnchanged(t *testing.T) {
	p := NewPool()
	if _, err := p.Resolve(""); !errors.Is(err, ErrNoSession) {
		t.Fatalf("empty pool: %v", err)
	}
	if _, err := p.Add(newTestSession("prod", "aaaa1111bbbb2222")); err != nil {
		t.Fatal(err)
	}
	if s, err := p.Resolve(""); err != nil || s.name != "prod" {
		t.Fatalf("sole session must resolve implicitly: %v", err)
	}
	if _, err := p.Add(newTestSession("staging", "cccc3333dddd4444")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Resolve(""); !errors.Is(err, ErrAmbiguousTarget) {
		t.Fatalf("two sessions must require an explicit target: %v", err)
	}
	if s, err := p.Resolve("cccc3333"); err != nil || s.name != "staging" {
		t.Fatalf("sid handle must resolve: %v", err)
	}
	if _, err := p.Resolve("zzzz"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("unknown target: %v", err)
	}
}

// TestSessionInfoJSONShape pins the exact ls --json field names.
func TestSessionInfoJSONShape(t *testing.T) {
	b, err := json.Marshal(SessionInfo{Name: "lab", SID: "abcd1234efgh", Long: true, TTLLeftS: -1, Invalid: true, InvalidReason: wire.CodeBadTicket})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"name", "sid", "os", "arch", "long", "state", "invalid", "invalid_reason", "shell_default", "shell_recommended", "ttl_left_sec", "queue_depth", "created_at"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("ls --json entry missing %q: %s", k, b)
		}
	}
	if m["ttl_left_sec"].(float64) != -1 {
		t.Fatalf("ttl_left_sec = %v", m["ttl_left_sec"])
	}
}

// TestAliasNeverShadowsSidHandle: a session explicitly named after another
// session's sid handle must be renamed, so the sid handle keeps working
// (requirements: sid 的前 HandleLen 位 SHALL 始终可作备用句柄).
func TestAliasNeverShadowsSidHandle(t *testing.T) {
	p := NewPool()
	if _, err := p.Add(newTestSession("prod", "abcd1234efgh5678")); err != nil {
		t.Fatal(err)
	}
	name, err := p.Add(newTestSession("abcd1234", "ffff0000aaaa1111"))
	if err != nil {
		t.Fatal(err)
	}
	if name == "abcd1234" {
		t.Fatalf("alias shadowed prod's sid handle: %q", name)
	}
	if s, err := p.Resolve("abcd1234"); err != nil || s.name != "prod" {
		t.Fatalf("sid handle must still resolve to prod: %v", err)
	}
	if s, err := p.Resolve(name); err != nil || s.name != name {
		t.Fatalf("renamed alias must resolve: %v", err)
	}
}

// TestAliasSidCollisionIsAmbiguous: when an alias already exists and a later
// session's sid happens to start with it, neither handle may be picked
// silently — the target is ambiguous.
func TestAliasSidCollisionIsAmbiguous(t *testing.T) {
	p := NewPool()
	if _, err := p.Add(newTestSession("abcd1234", "ffff0000aaaa1111")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Add(newTestSession("prod", "abcd1234efgh5678")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Resolve("abcd1234"); !errors.Is(err, ErrAmbiguousTarget) {
		t.Fatalf("alias/sid-handle collision must be ambiguous, got %v", err)
	}
	// Each session is still reachable by its own unambiguous handle.
	if s, err := p.Resolve("prod"); err != nil || s.name != "prod" {
		t.Fatalf("prod alias must resolve: %v", err)
	}
	if s, err := p.Resolve("ffff0000"); err != nil || s.name != "abcd1234" {
		t.Fatalf("other sid handle must resolve: %v", err)
	}
}
