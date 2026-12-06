package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/resultblock"
	"github.com/aceaura/tether/internal/thumb"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/transport/wss"
	"github.com/aceaura/tether/internal/wire"
)

// capsWaitTimeout bounds the wait for the agent's capabilities manifest after
// pairing (requirement 4.1: the agent reports within 2s; allow slack).
const capsWaitTimeout = 10 * time.Second

// ConnectOptions configures a new session pairing.
type ConnectOptions struct {
	Code  string      // pair code as shown by the agent
	Name  string      // desired local alias; "" derives from remote hostname
	Relay string      // relay URL or tether1 token; "" uses configured default
	WSS   wss.Options // transport tunables (tests inject short backoff)
	// Audit is the daemon-level sink (config.ClientAuditPath()). It is only
	// used as a fallback when the session's own audit file cannot be opened;
	// session events normally go to <home>/client-audit-<sid8>.log
	// (multi-session-desktop requirement 5.1).
	Audit *Audit
}

// Session is one paired remote held by the daemon: it owns the transport,
// session keys, nonce counters, cached capabilities and heartbeat, and
// serializes commands through a per-session FIFO queue (requirement 11A.1).
type Session struct {
	tr       transport.Transport
	sid      string
	secret   string
	name     string
	queue    *Queue
	audit    *Audit
	ownAudit bool // true when audit was opened by this session and must be closed with it

	recvCtx    context.Context
	recvCancel context.CancelFunc
	done       chan struct{}
	closeOnce  sync.Once
	capsReady  chan struct{}
	capsOnce   sync.Once
	createdAt  time.Time

	mu            sync.Mutex
	caps          caps.Capabilities
	lastHB        time.Time
	uptimeS       int64
	ttlLeftS      int64
	long          bool // relay echo first, then agent-reported mode (requirement 3.9)
	closed        bool
	closeWhy      string
	invalid       bool   // relay record gone: re-pair required (requirement 5.3)
	invalidReason string // wire err code that made the session invalid
	hold          *Hold  // exclusive harness lock (design §9.7); guarded by mu
	waiters       map[string]chan proto.Result
	waitersInput  map[string]chan proto.InputResult
	waitersScreen map[string]chan proto.ScreenResult
}

// sessionAudit opens the per-session audit file derived from the sid
// (multi-session-desktop requirement 5.1). When it cannot be opened the
// session degrades to the daemon-level sink (nil = no controller log) and
// keeps running (design: 审计文件不可用 → 该会话日志降级).
func sessionAudit(sid string, fallback *Audit) (*Audit, bool) {
	path := SessionAuditPath(sid)
	a, err := NewAudit(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tether-control-daemon: session audit unavailable (%s): %v\n", path, err)
		return fallback, false
	}
	return a, true
}

// Connect pairs with the agent over the relay, fetches the capabilities
// manifest and constructs the session object (design §9.5).
func Connect(ctx context.Context, opt ConnectOptions) (*Session, error) {
	relay := opt.Relay
	if relay == "" {
		f, err := config.Load()
		if err != nil {
			return nil, &RPCError{Code: CodeConfig, Message: err.Error()}
		}
		relay = f.Get("TETHER_RELAY_URL")
	}
	u, err := config.ParseRelayURL(relay)
	if err != nil {
		return nil, &RPCError{Code: CodeConfig, Message: err.Error()}
	}
	conn, info, err := pairWithRetry(ctx, u, opt)
	if err != nil {
		return nil, err
	}
	audit, ownAudit := sessionAudit(info.Sid, opt.Audit)
	rctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		tr:            conn,
		sid:           info.Sid,
		long:          info.Long, // relay echo; caps (agent-reported) overrides it below
		secret:        info.Session.HMACSecret(),
		name:          opt.Name,
		queue:         NewQueue(MaxQueueDepth),
		audit:         audit,
		ownAudit:      ownAudit,
		recvCtx:       rctx,
		recvCancel:    cancel,
		done:          make(chan struct{}),
		capsReady:     make(chan struct{}),
		createdAt:     time.Now(),
		waiters:       make(map[string]chan proto.Result),
		waitersInput:  make(map[string]chan proto.InputResult),
		waitersScreen: make(map[string]chan proto.ScreenResult),
	}
	go s.recvLoop()

	if err := s.requestCaps(ctx); err != nil {
		s.Close()
		return nil, err
	}
	if s.name == "" {
		s.name = DeriveName(s.Caps().Hostname)
	}
	c := s.Caps()
	s.audit.Logf("START sid=%s name=%s host=%s mode=%s os=%s arch=%s shell=%s long=%v",
		s.sid, s.name, c.Hostname, c.Mode, c.OS, c.Arch, c.ShellRecommended, c.Long)
	return s, nil
}

// pairRetryWindow bounds retries on pair_not_found: the agent prints its pair
// code before its hello registers with the relay, so a fast client can race
// ahead of the slot (tasks.md 任务 12 e2e note). Other errors fail immediately.
const (
	pairRetryWindow   = 10 * time.Second
	pairRetryInterval = 200 * time.Millisecond
)

func pairWithRetry(ctx context.Context, u string, opt ConnectOptions) (*wss.Conn, wss.PairedInfo, error) {
	deadline := time.Now().Add(pairRetryWindow)
	for {
		conn, info, err := wss.Pair(ctx, wss.PairOptions{URL: u, Code: opt.Code, Options: opt.WSS})
		if err == nil {
			return conn, info, nil
		}
		var fe *wss.FrameError
		if !errors.As(err, &fe) || fe.Code != wire.CodePairNotFound || time.Now().After(deadline) {
			return nil, wss.PairedInfo{}, err
		}
		select {
		case <-ctx.Done():
			return nil, wss.PairedInfo{}, ctx.Err()
		case <-time.After(pairRetryInterval):
		}
	}
}

// requestCaps sends a signed caps_request ctrl and waits for the manifest.
func (s *Session) requestCaps(ctx context.Context) error {
	ctrl := proto.Ctrl{ID: proto.NewID(), TS: time.Now().Unix(), Type: "caps_request"}
	proto.SignCtrl(s.secret, &ctrl)
	body, err := json.Marshal(ctrl)
	if err != nil {
		return err
	}
	if err := s.tr.Send(ctx, transport.Envelope{Kind: transport.KindCtrl, Body: body}); err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(ctx, capsWaitTimeout)
	defer cancel()
	select {
	case <-s.capsReady:
		return nil
	case <-s.done:
		return fmt.Errorf("%w: session closed before capabilities arrived", transport.ErrClosed)
	case <-tctx.Done():
		return fmt.Errorf("timed out waiting for capabilities manifest")
	}
}

// Exec enqueues a command, sends it and waits for the result correlated by ID
// (ported from qcs-bridge waitResult). noWait fails fast with ErrBusy when the
// session is busy (requirement 11B.3).
func (s *Session) Exec(ctx context.Context, c proto.Command, noWait bool) (proto.Result, error) {
	if c.Timeout <= 0 {
		c.Timeout = proto.DefaultCmdTimeout
	}
	if c.Timeout > proto.MaxCmdTimeout {
		c.Timeout = proto.MaxCmdTimeout
	}
	c.ID = proto.NewID()
	c.TS = time.Now().Unix()
	proto.SignCommand(s.secret, &c)

	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second+ResultWaitBuffer)
	defer cancel()

	// Exclusive-hold gate runs before queue.Acquire (design §9.7): a live
	// hold owned by another client fails fast with code "held".
	if err := s.checkHold(c.Client); err != nil {
		return proto.Result{}, err
	}

	release, err := s.queue.Acquire(waitCtx, noWait)
	if err != nil {
		return proto.Result{}, err
	}
	defer release()

	ch := make(chan proto.Result, 1)
	s.mu.Lock()
	s.waiters[c.ID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiters, c.ID)
		s.mu.Unlock()
	}()

	body, err := json.Marshal(c)
	if err != nil {
		return proto.Result{}, err
	}
	s.audit.Logf("SEND cmd id=%s client=%s shell=%s cwd=%s timeout=%ds\n  cmd: %s",
		c.ID, c.Client, c.Shell, c.Cwd, c.Timeout, strings.ReplaceAll(c.Cmd, "\n", "\n  "))
	if err := s.tr.Send(waitCtx, transport.Envelope{Kind: transport.KindCmd, Body: body}); err != nil {
		s.audit.Logf("ERROR send cmd id=%s: %v", c.ID, err)
		return proto.Result{}, err
	}
	select {
	case res := <-ch:
		if res.Rejected != "" {
			s.audit.Logf("REJECTED id=%s reason=%q", res.ID, res.Rejected)
		} else {
			s.audit.Logf("RECV res id=%s exit=%d dur=%dms truncated=%v timed_out=%v\n%s%s",
				res.ID, res.ExitCode, res.DurationMs, res.Truncated, res.TimedOut,
				resultblock.Sections(res.Stdout, res.Stderr), resultblock.Terminator)
		}
		return res, nil
	case <-s.done:
		s.audit.Logf("ERROR cmd id=%s: session offline", c.ID)
		return proto.Result{}, fmt.Errorf("%w: session offline, re-pair required", transport.ErrClosed)
	case <-waitCtx.Done():
		s.audit.Logf("ERROR cmd id=%s: timed out waiting for result", c.ID)
		return proto.Result{}, fmt.Errorf("timed out waiting for result of command %s (agent offline? run status)", c.ID)
	}
}

// Input mirrors Exec for an input event batch: op-timeout clamp, hold gate,
// FIFO queue, sign, send, wait for the correlated input_result.
func (s *Session) Input(ctx context.Context, c proto.Input) (proto.InputResult, error) {
	c.Timeout = opTimeoutClamp(c.Timeout)
	c.ID = proto.NewID()
	c.TS = time.Now().Unix()
	proto.SignInput(s.secret, &c)

	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second+ResultWaitBuffer)
	defer cancel()
	if err := s.checkHold(c.Client); err != nil {
		return proto.InputResult{}, err
	}
	release, err := s.queue.Acquire(waitCtx, false)
	if err != nil {
		return proto.InputResult{}, err
	}
	defer release()

	ch := make(chan proto.InputResult, 1)
	s.mu.Lock()
	s.waitersInput[c.ID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waitersInput, c.ID)
		s.mu.Unlock()
	}()

	body, err := json.Marshal(c)
	if err != nil {
		return proto.InputResult{}, err
	}
	purpose := proto.ClampPurpose(c.Purpose)
	s.audit.Logf("SEND input id=%s client=%s events=%d purpose=%q", c.ID, c.Client, len(c.Events), purpose)
	if err := s.tr.Send(waitCtx, transport.Envelope{Kind: transport.KindInput, Body: body}); err != nil {
		s.audit.Logf("ERROR send input id=%s: %v", c.ID, err)
		return proto.InputResult{}, err
	}
	select {
	case res := <-ch:
		if res.Rejected != "" {
			s.audit.Logf("REJECTED id=%s reason=%q", res.ID, res.Rejected)
		} else {
			s.audit.Logf("EXEC input id=%s injected=%d dur=%dms purpose=%q\n  %s",
				res.ID, res.Injected, res.DurationMs, purpose, inputspec.AuditSummary(c.Events))
		}
		return res, nil
	case <-s.done:
		s.audit.Logf("ERROR input id=%s: session offline", c.ID)
		return proto.InputResult{}, fmt.Errorf("%w: session offline, re-pair required", transport.ErrClosed)
	case <-waitCtx.Done():
		s.audit.Logf("ERROR input id=%s: timed out waiting for result", c.ID)
		return proto.InputResult{}, fmt.Errorf("timed out waiting for result of input %s (agent offline? run status)", c.ID)
	}
}

// Screen mirrors Exec for a single monitor capture.
func (s *Session) Screen(ctx context.Context, c proto.Screen) (proto.ScreenResult, error) {
	c.Timeout = opTimeoutClamp(c.Timeout)
	c.ID = proto.NewID()
	c.TS = time.Now().Unix()
	proto.SignScreen(s.secret, &c)

	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second+ResultWaitBuffer)
	defer cancel()
	if err := s.checkHold(c.Client); err != nil {
		return proto.ScreenResult{}, err
	}
	release, err := s.queue.Acquire(waitCtx, false)
	if err != nil {
		return proto.ScreenResult{}, err
	}
	defer release()

	ch := make(chan proto.ScreenResult, 1)
	s.mu.Lock()
	s.waitersScreen[c.ID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waitersScreen, c.ID)
		s.mu.Unlock()
	}()

	body, err := json.Marshal(c)
	if err != nil {
		return proto.ScreenResult{}, err
	}
	s.audit.Logf("SEND screen id=%s client=%s monitor=%d level=%d", c.ID, c.Client, c.Monitor, c.Level)
	if err := s.tr.Send(waitCtx, transport.Envelope{Kind: transport.KindScreen, Body: body}); err != nil {
		s.audit.Logf("ERROR send screen id=%s: %v", c.ID, err)
		return proto.ScreenResult{}, err
	}
	select {
	case res := <-ch:
		if res.Rejected != "" {
			s.audit.Logf("REJECTED id=%s reason=%q", res.ID, res.Rejected)
			return res, nil
		}
		raw, derr := base64.StdEncoding.DecodeString(res.PNG)
		thumbPath := ""
		if derr == nil {
			name := res.SHA256
			if len(name) > 12 {
				name = name[:12]
			}
			if name == "" {
				name = res.ID
			}
			if p, terr := thumb.Save(raw, config.ScreenDir(), name); terr == nil {
				thumbPath = p
			}
		}
		s.audit.Logf("EXEC screen id=%s level=%d bytes=%d sha=%.12s %dx%d monitor=%d dur=%dms thumb=%q",
			res.ID, res.Level, len(raw), res.SHA256, res.Width, res.Height, res.Monitor, res.DurationMs, thumbPath)
		return res, nil
	case <-s.done:
		s.audit.Logf("ERROR screen id=%s: session offline", c.ID)
		return proto.ScreenResult{}, fmt.Errorf("%w: session offline, re-pair required", transport.ErrClosed)
	case <-waitCtx.Done():
		s.audit.Logf("ERROR screen id=%s: timed out waiting for result", c.ID)
		return proto.ScreenResult{}, fmt.Errorf("timed out waiting for result of screen %s (agent offline? run status)", c.ID)
	}
}

func opTimeoutClamp(t int) int {
	if t <= 0 {
		return proto.DefaultOpTimeout
	}
	if t > proto.MaxOpTimeout {
		return proto.MaxOpTimeout
	}
	return t
}

// recvLoop dispatches inbound messages: results wake the matching waiter,
// heartbeats refresh freshness, ctrl caps fills the manifest and bye marks the
// session closed (design §9.5).
func (s *Session) recvLoop() {
	defer close(s.done)
	for {
		e, err := s.tr.Recv(s.recvCtx)
		if err != nil {
			if reason := invalidReasonFor(err); reason != "" {
				s.markInvalidated(reason)
			} else {
				s.markClosed("transport closed")
			}
			return
		}
		switch e.Kind {
		case transport.KindRes:
			var r proto.Result
			if json.Unmarshal(e.Body, &r) != nil || !proto.VerifyResult(s.secret, r) {
				continue
			}
			s.mu.Lock()
			ch := s.waiters[r.ID]
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- r:
				default:
				}
			}
		case transport.KindInputRes:
			var r proto.InputResult
			if json.Unmarshal(e.Body, &r) != nil || !proto.VerifyInputResult(s.secret, r) {
				continue
			}
			s.mu.Lock()
			ch := s.waitersInput[r.ID]
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- r:
				default:
				}
			}
		case transport.KindScreenRes:
			var r proto.ScreenResult
			if json.Unmarshal(e.Body, &r) != nil || !proto.VerifyScreenResult(s.secret, r) {
				continue
			}
			s.mu.Lock()
			ch := s.waitersScreen[r.ID]
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- r:
				default:
				}
			}
		case transport.KindHB:
			var h proto.Heartbeat
			if json.Unmarshal(e.Body, &h) != nil || !proto.VerifyHeartbeat(s.secret, h) {
				continue
			}
			s.mu.Lock()
			s.lastHB = time.Now()
			s.uptimeS = h.UptimeS
			s.ttlLeftS = h.TTLLeftS
			s.mu.Unlock()
		case transport.KindCtrl:
			var ctrl proto.Ctrl
			if json.Unmarshal(e.Body, &ctrl) != nil || proto.VerifyCtrl(s.secret, ctrl) != nil {
				continue
			}
			switch ctrl.Type {
			case "caps":
				var c caps.Capabilities
				if json.Unmarshal(ctrl.Data, &c) == nil {
					s.mu.Lock()
					s.caps = c
					s.ttlLeftS = c.TTLLeftS
					// The agent is authoritative for the session mode
					// (requirement 3.9): a long-lived agent paired through a
					// controller that asked for a short session is displayed
					// as long, and vice versa.
					s.long = c.Long
					s.mu.Unlock()
					s.capsOnce.Do(func() { close(s.capsReady) })
				}
			case "bye":
				s.markClosed("peer sent bye")
				return
			}
		}
	}
}

func (s *Session) markClosed(reason string) {
	s.mu.Lock()
	first := !s.closed
	if first {
		s.closed = true
		s.closeWhy = reason
	}
	s.hold = nil // session close clears the hold (design §9.7)
	s.mu.Unlock()
	if first {
		s.audit.Logf("BYE reason=%q", reason)
	}
}

// permanentRejectionCodes are the relay err codes that mean the relay no
// longer holds a record for this session: resume can never succeed, so the
// session is unusable until it is re-paired. The transport surfaces them as a
// terminal transport.ErrClosed wrapping the wire code (internal/transport/wss
// conn.go doResume / readLoop), which is the only channel available to the
// daemon — wss does not expose the paired/resumed echo.
var permanentRejectionCodes = []string{wire.CodeSessionNotFound, wire.CodeBadTicket}

// invalidReasonFor classifies a terminal transport error. It returns the wire
// err code when the relay permanently rejected the session (multi-session-
// desktop requirement 5.3), or "" for every other close reason (peer bye,
// client close, decrypt failure, transient auth window).
func invalidReasonFor(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, code := range permanentRejectionCodes {
		if strings.Contains(msg, code) {
			return code
		}
	}
	return ""
}

// markInvalidated closes the session but keeps it in the pool, flagged with
// the relay reason. A session whose relay record expired must never disappear
// silently: the operator has to see why and decide between re-pairing and
// removing it (multi-session-desktop requirement 5.3).
func (s *Session) markInvalidated(reason string) {
	s.mu.Lock()
	first := !s.closed
	if first {
		s.closed = true
		s.closeWhy = "relay rejected resume: " + reason
		s.invalid = true
		s.invalidReason = reason
	}
	s.hold = nil
	s.mu.Unlock()
	if first {
		s.audit.Logf("INVALID reason=%q relay record gone; re-pair required", reason)
	}
}

// Status returns the session summary with ONLINE/STALE/OFFLINE judged against
// StaleAfter (ported from qcs-bridge, design §9.5). A long-lived session
// reports TTLLeftS = -1: it has no expiry (multi-session-desktop
// requirement 5.2).
func (s *Session) Status() SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := "ONLINE"
	switch {
	case s.closed:
		state = "OFFLINE"
	case !s.lastHB.IsZero() && time.Since(s.lastHB) > StaleAfter:
		state = "STALE"
	}
	ttl := s.ttlLeftS
	if ttl == 0 {
		ttl = s.caps.TTLLeftS
	}
	if s.long {
		ttl = -1 // long-lived: no expiry
	}
	var heldBy, holdExpires string
	if h := s.holdLocked(); h != nil {
		heldBy = h.Client
		holdExpires = h.Expires.UTC().Format(time.RFC3339)
	}
	return SessionInfo{
		Name:             s.name,
		SID:              s.sid,
		OS:               s.caps.OS,
		Arch:             s.caps.Arch,
		Mode:             s.caps.Mode,
		Long:             s.long,
		State:            state,
		Invalid:          s.invalid,
		InvalidReason:    s.invalidReason,
		ShellDefault:     s.caps.ShellDefault,
		ShellRecommended: s.caps.ShellRecommended,
		TTLLeftS:         ttl,
		QueueDepth:       s.queue.Depth(),
		CreatedAt:        s.createdAt.Unix(),
		HeldBy:           heldBy,
		HoldExpiresAt:    holdExpires,
	}
}

// statusReport is the status RPC result shape (design §9.3).
func (s *Session) statusReport() map[string]any {
	s.mu.Lock()
	var ageMS int64
	if !s.lastHB.IsZero() {
		ageMS = time.Since(s.lastHB).Milliseconds()
	}
	up, ttl, long, invalid, invalidReason := s.uptimeS, s.ttlLeftS, s.long, s.invalid, s.invalidReason
	s.mu.Unlock()
	if long {
		ttl = -1
	}
	return map[string]any{
		"state":          s.Status().State,
		"long":           long,
		"invalid":        invalid,
		"invalid_reason": invalidReason,
		"last_hb_age_ms": ageMS,
		"uptime_sec":     up,
		"ttl_left_sec":   ttl,
	}
}

// Caps returns the cached capabilities manifest.
func (s *Session) Caps() caps.Capabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps
}

// InfoResult is the info RPC result: the agent capabilities manifest with the
// controller-side session fields flattened on top, so `info --json` stays a
// superset of the manifest while exposing the session mode (requirement 3.7).
type InfoResult struct {
	caps.Capabilities
	Long          bool   `json:"long"`
	Invalid       bool   `json:"invalid"`
	InvalidReason string `json:"invalid_reason,omitempty"`
}

// info returns the manifest plus the session mode / validity flags. The
// outer Long field wins over Capabilities.Long at JSON depth 0, so the value
// the controller displays is always the agent-reported one (requirement 3.9).
func (s *Session) info() InfoResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return InfoResult{Capabilities: s.caps, Long: s.long, Invalid: s.invalid, InvalidReason: s.invalidReason}
}

// Close sends bye, closes the transport, destroys the session keys and closes
// the session's own audit file (multi-session-desktop requirement 5.1).
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		ctrl := proto.Ctrl{ID: proto.NewID(), TS: time.Now().Unix(), Type: "bye"}
		proto.SignCtrl(s.secret, &ctrl)
		if body, err := json.Marshal(ctrl); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = s.tr.Send(ctx, transport.Envelope{Kind: transport.KindCtrl, Body: body})
			cancel()
		}
		_ = s.tr.Close()
		s.markClosed("closed by client")
		s.recvCancel()
		if s.ownAudit {
			_ = s.audit.Close()
		}
	})
	return nil
}
