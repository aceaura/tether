package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/screencap"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/wire"
)

const (
	DefaultTTL         = 2 * time.Hour
	DefaultIdleTimeout = 15 * time.Minute
	HeartbeatInterval  = 60 * time.Second
)

type Options struct {
	Transport         transport.Transport
	Caps              caps.Capabilities
	Audit             *Audit
	Secret            string // HMAC secret derived from the session key
	TTL               time.Duration
	Idle              time.Duration
	HeartbeatInterval time.Duration // 0 → HeartbeatInterval
	SessionDir        string        // "" → config.SessionDir()/<sid>
	OnResult          func(proto.Command, proto.Result)
	HID               hid.Backend       // nil → hid.Default()
	Cap               screencap.Backend // nil → screencap.Default()

	// Long selects the long-lived session mode (multi-session-desktop
	// requirement 3.4): TTL and idle timeout never fire, the heartbeat and
	// the wire keepalive keep running, and the session only ends when the
	// context is cancelled or one side says bye.
	Long bool
}

type Agent struct {
	tr      transport.Transport
	caps    caps.Capabilities
	audit   *Audit
	dedupe  *wire.Dedupe
	secret  string
	started time.Time
	ttl     time.Duration
	idle    time.Duration
	hbEvery time.Duration
	long    bool
	busy    atomic.Bool
	sessDir string
	hidB    hid.Backend
	capB    screencap.Backend

	onResult   func(proto.Command, proto.Result)
	runningID  atomic.Value // string: command currently executing
	idleUntil  atomic.Int64 // unix nano deadline
	stopReason atomic.Value // string
	stopOnce   sync.Once
	cancel     context.CancelFunc

	termMu  sync.Mutex
	termErr error // transport error that ended the most recent Run
}

// New assembles dependencies and creates the session directory; it performs
// no network actions.
func New(opt Options) (*Agent, error) {
	if opt.Transport == nil || opt.Audit == nil {
		return nil, errors.New("agentcore: transport and audit are required")
	}
	if opt.TTL <= 0 {
		opt.TTL = DefaultTTL
	}
	if opt.Idle <= 0 {
		opt.Idle = DefaultIdleTimeout
	}
	if opt.HeartbeatInterval <= 0 {
		opt.HeartbeatInterval = HeartbeatInterval
	}
	if opt.HID == nil {
		opt.HID = hid.Default()
	}
	if opt.Cap == nil {
		opt.Cap = screencap.Default()
	}
	sessDir := opt.SessionDir
	if sessDir == "" {
		sessDir = filepath.Join(config.SessionDir(), opt.Transport.SessionID())
	}
	if err := os.MkdirAll(sessDir, 0700); err != nil {
		return nil, err
	}
	a := &Agent{
		tr:       opt.Transport,
		caps:     opt.Caps,
		audit:    opt.Audit,
		dedupe:   wire.NewDedupe(wire.DedupeWindow, time.Now),
		secret:   opt.Secret,
		started:  time.Now(),
		ttl:      opt.TTL,
		idle:     opt.Idle,
		hbEvery:  opt.HeartbeatInterval,
		long:     opt.Long,
		sessDir:  sessDir,
		onResult: opt.OnResult,
		hidB:     opt.HID,
		capB:     opt.Cap,
	}
	a.runningID.Store("")
	a.stopReason.Store("")
	a.touchIdle()
	return a, nil
}

// Run is the main loop: heartbeat and lifecycle goroutines plus sequential
// inbound message handling until an exit condition fires.
func (a *Agent) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	defer cancel()

	go func() {
		reason := a.lifecycleLoop(ctx)
		a.stopOnce.Do(func() { a.stopReason.Store(reason) })
		cancel()
	}()
	go a.heartbeatLoop(ctx)

	a.audit.Logf("START mode=%s host=%s user=%s ttl=%s long=%v agent=%s",
		a.caps.Mode, a.caps.Hostname, a.caps.User, a.ttl, a.long, a.caps.AgentVersion)

	for {
		e, err := a.tr.Recv(ctx)
		if err != nil {
			reason, _ := a.stopReason.Load().(string)
			if reason == "" {
				if errors.Is(err, transport.ErrClosed) {
					reason = "session_closed"
				} else if ctx.Err() != nil {
					reason = "interrupted"
				} else {
					reason = "transport_error"
				}
				a.stopOnce.Do(func() { a.stopReason.Store(reason) })
			}
			// An intentional end (ctx cancellation, TTL / idle expiry) is not a
			// terminal transport failure: TerminalErr must stay nil so callers
			// do not report it as a relay rejection or fail the process.
			if ctx.Err() == nil {
				a.setTerminalErr(err)
			}
			a.cleanup(reason)
			if reason == "transport_error" {
				return err
			}
			return nil
		}
		if err := a.handleEnvelope(ctx, e); err != nil {
			if errors.Is(err, errPeerBye) {
				a.stopOnce.Do(func() { a.stopReason.Store("peer_bye") })
				a.cleanup("peer_bye")
				return nil
			}
			a.audit.Logf("ERROR handle envelope: %v", err)
		}
	}
}

var errPeerBye = errors.New("peer said bye")

func (a *Agent) handleEnvelope(ctx context.Context, e transport.Envelope) error {
	switch e.Kind {
	case transport.KindCmd:
		var c proto.Command
		if err := json.Unmarshal(e.Body, &c); err != nil {
			return err
		}
		a.audit.Logf("RECV id=%s client=%s shell=%s cwd=%s timeout=%ds\n  cmd: %s",
			c.ID, c.Client, c.Shell, c.Cwd, c.Timeout, strings.ReplaceAll(c.Cmd, "\n", "\n  "))
		res := a.handleCommand(ctx, c)
		if res.ID == "" {
			return nil // dropped: duplicate or failed verification
		}
		body, err := json.Marshal(res)
		if err != nil {
			return err
		}
		if a.onResult != nil {
			a.onResult(c, res)
		}
		return a.tr.Send(ctx, transport.Envelope{Kind: transport.KindRes, Body: body})
	case transport.KindInput:
		var c proto.Input
		if err := json.Unmarshal(e.Body, &c); err != nil {
			return err
		}
		a.audit.Logf("RECV input id=%s client=%s events=%d purpose=%q", c.ID, c.Client, len(c.Events), proto.ClampPurpose(c.Purpose))
		res := a.handleInput(ctx, c)
		if res.ID == "" {
			return nil
		}
		body, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return a.tr.Send(ctx, transport.Envelope{Kind: transport.KindInputRes, Body: body})
	case transport.KindScreen:
		var c proto.Screen
		if err := json.Unmarshal(e.Body, &c); err != nil {
			return err
		}
		a.audit.Logf("RECV screen id=%s client=%s monitor=%d", c.ID, c.Client, c.Monitor)
		res := a.handleScreen(ctx, c)
		if res.ID == "" {
			return nil
		}
		body, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return a.tr.Send(ctx, transport.Envelope{Kind: transport.KindScreenRes, Body: body})
	case transport.KindCtrl:
		var ctrl proto.Ctrl
		if err := json.Unmarshal(e.Body, &ctrl); err != nil {
			return err
		}
		if err := proto.VerifyCtrl(a.secret, ctrl); err != nil {
			a.audit.Logf("REJECTED ctrl id=%s reason=%q", ctrl.ID, err.Error())
			return nil
		}
		switch ctrl.Type {
		case "caps_request":
			return a.sendCaps(ctx)
		case "bye":
			return errPeerBye
		}
		return nil
	default:
		// Old agents only know cmd/ctrl; unknown kinds are logged and dropped
		// (requirement 4.3).
		a.audit.Logf("ERROR unknown envelope kind %q dropped", e.Kind)
		return nil
	}
}

func (a *Agent) sendCaps(ctx context.Context) error {
	c := a.caps
	c.TTLLeftS = a.ttlLeftS()
	c.Long = a.long
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	ctrl := proto.Ctrl{ID: proto.NewID(), TS: time.Now().Unix(), Type: "caps", Data: data}
	proto.SignCtrl(a.secret, &ctrl)
	body, err := json.Marshal(ctrl)
	if err != nil {
		return err
	}
	return a.tr.Send(ctx, transport.Envelope{Kind: transport.KindCtrl, Body: body})
}

// ttlLeftS reports the remaining lifetime in seconds. A long-lived session
// has no deadline, so it reports 0 (multi-session-desktop requirement 3.4).
func (a *Agent) ttlLeftS() int64 {
	if a.long {
		return 0
	}
	left := a.started.Add(a.ttl).Sub(time.Now())
	if left < 0 {
		return 0
	}
	return int64(left.Seconds())
}

// StopReason returns the exit reason recorded by the most recent Run
// ("ttl_expired", "idle_timeout", "interrupted", "session_closed",
// "transport_error" or "peer_bye"); empty before Run starts.
func (a *Agent) StopReason() string {
	r, _ := a.stopReason.Load().(string)
	return r
}

// TerminalErr returns the transport error that ended the most recent Run, or
// nil when the session ended without one (peer bye, ctx cancellation, TTL or
// idle expiry). The long-lived re-pair loop uses it to tell a relay rejection
// apart from an intentional disconnect.
func (a *Agent) TerminalErr() error {
	a.termMu.Lock()
	defer a.termMu.Unlock()
	return a.termErr
}

func (a *Agent) setTerminalErr(err error) {
	a.termMu.Lock()
	a.termErr = err
	a.termMu.Unlock()
}
