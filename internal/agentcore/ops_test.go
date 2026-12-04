package agentcore

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/policy"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/screencap"
	"github.com/aceaura/tether/internal/transport"
)

type opsHID struct {
	sup      hid.Support
	injected int
	err      error
	calls    int
	gotEv    []proto.InputEvent
}

func (f *opsHID) Probe() hid.Support { return f.sup }
func (f *opsHID) Inject(_ context.Context, ev []proto.InputEvent, _ inputspec.Rect) (int, error) {
	f.calls++
	f.gotEv = ev
	if f.err != nil {
		return f.injected, f.err
	}
	if f.injected == 0 {
		return len(ev), nil
	}
	return f.injected, nil
}

type opsCap struct {
	sup      hid.Support
	mons     []screencap.Monitor
	png      []byte
	w, h     int
	err      error
	calls    int
	gotLevel int
}

func (f *opsCap) Probe() (hid.Support, []screencap.Monitor) { return f.sup, f.mons }
func (f *opsCap) Capture(_ context.Context, _, level int) ([]byte, int, int, error) {
	f.calls++
	f.gotLevel = level
	return f.png, f.w, f.h, f.err
}

func opsCaps(t *testing.T) caps.Capabilities {
	t.Helper()
	c := testCaps(t)
	c.Input = hid.Support{Supported: true, Backend: "fake"}
	c.Screen = caps.ScreenSupport{
		Support:  hid.Support{Supported: true, Backend: "fake"},
		Monitors: []screencap.Monitor{{Index: 0, W: 1920, H: 1080, Primary: true}},
	}
	return c
}

func newOpsAgent(t *testing.T, mode policy.Mode, h *opsHID, cp *opsCap) (*Agent, string) {
	t.Helper()
	return newTestAgent(t, newFakeTransport(), mode, func(o *Options) {
		o.Caps = opsCaps(t)
		o.HID = h
		o.Cap = cp
	})
}

func signedInput(ev []proto.InputEvent) proto.Input {
	c := proto.Input{ID: proto.NewID(), TS: time.Now().Unix(), Events: ev, Timeout: 30}
	proto.SignInput(testSecret, &c)
	return c
}

func signedScreen(monitor int) proto.Screen {
	c := proto.Screen{ID: proto.NewID(), TS: time.Now().Unix(), Monitor: monitor, Timeout: 30}
	proto.SignScreen(testSecret, &c)
	return c
}

func signedScreenLevel(monitor, level int) proto.Screen {
	c := proto.Screen{ID: proto.NewID(), TS: time.Now().Unix(), Monitor: monitor, Level: level, Timeout: 30}
	proto.SignScreen(testSecret, &c)
	return c
}

func TestScreenLevelPassThroughAndEcho(t *testing.T) {
	cp := &opsCap{sup: hid.Support{Supported: true}, png: []byte{0x89, 'P', 'N', 'G'}, w: 8, h: 8}
	a, auditPath := newOpsAgent(t, policy.ModeAuto, &opsHID{}, cp)
	s := a.handleScreen(context.Background(), signedScreenLevel(0, 2))
	if s.Rejected != "" || s.Level != 2 || cp.gotLevel != 2 {
		t.Fatalf("level must pass through and echo: %+v gotLevel=%d", s, cp.gotLevel)
	}
	if !proto.VerifyScreenResult(testSecret, s) {
		t.Fatal("bad signature")
	}
	audit := auditContent(t, auditPath)
	if !strings.Contains(audit, "level=2") {
		t.Fatalf("audit missing level: %s", audit)
	}
	if strings.Contains(audit, s.PNG) {
		t.Fatal("audit leaked base64 image")
	}
}

func TestScreenInvalidLevelZeroCapture(t *testing.T) {
	cp := &opsCap{sup: hid.Support{Supported: true}, png: []byte{0x89, 'P', 'N', 'G'}, w: 8, h: 8}
	a, _ := newOpsAgent(t, policy.ModeAuto, &opsHID{}, cp)
	for _, lvl := range []int{-1, proto.MaxScreenLevel + 1} {
		s := a.handleScreen(context.Background(), signedScreenLevel(0, lvl))
		if s.Rejected != "invalid_level" {
			t.Fatalf("level %d: want invalid_level, got %+v", lvl, s)
		}
	}
	if cp.calls != 0 {
		t.Fatalf("invalid level must not capture, calls=%d", cp.calls)
	}
}

func TestInputValidateFirstZeroInjection(t *testing.T) {
	h := &opsHID{sup: hid.Support{Supported: true}}
	a, _ := newOpsAgent(t, policy.ModeAuto, h, &opsCap{})
	res := a.handleInput(context.Background(), signedInput([]proto.InputEvent{{Type: "key", Key: "bogus", Action: "down"}}))
	if res.Rejected == "" || !strings.Contains(res.Rejected, "input_invalid") {
		t.Fatalf("want input_invalid reject, got %+v", res)
	}
	if h.calls != 0 {
		t.Fatalf("validate-first must not inject, calls=%d", h.calls)
	}
}

func TestInputHappyAndAuditRedaction(t *testing.T) {
	h := &opsHID{sup: hid.Support{Supported: true}}
	a, auditPath := newOpsAgent(t, policy.ModeAuto, h, &opsCap{})
	ev, err := inputspec.ParseEvents([]string{"key:ctrl+a", "text:secretpw"})
	if err != nil {
		t.Fatal(err)
	}
	res := a.handleInput(context.Background(), signedInput(ev))
	if res.Rejected != "" || res.ExitCode != 0 || res.Injected != len(ev) {
		t.Fatalf("happy input: %+v", res)
	}
	if !proto.VerifyInputResult(testSecret, res) {
		t.Fatal("bad signature")
	}
	audit := auditContent(t, auditPath)
	if strings.Contains(audit, "secretpw") {
		t.Fatalf("audit leaked text: %s", audit)
	}
	if !strings.Contains(audit, "text <8 runes>") {
		t.Fatalf("audit missing rune count: %s", audit)
	}
}

func TestInputDedupe(t *testing.T) {
	h := &opsHID{sup: hid.Support{Supported: true}}
	a, _ := newOpsAgent(t, policy.ModeAuto, h, &opsCap{})
	c := signedInput([]proto.InputEvent{{Type: "key", Key: "a", Action: "down"}})
	if r := a.handleInput(context.Background(), c); r.ID == "" {
		t.Fatal("first dropped")
	}
	if r := a.handleInput(context.Background(), c); r.ID != "" {
		t.Fatal("duplicate not dropped")
	}
	if h.calls != 1 {
		t.Fatalf("calls=%d want 1", h.calls)
	}
}

func TestOpsBusySharedWithExec(t *testing.T) {
	h := &opsHID{sup: hid.Support{Supported: true}}
	a, _ := newOpsAgent(t, policy.ModeAuto, h, &opsCap{})
	a.busy.Store(true)
	a.runningID.Store("exec-running")
	r := a.handleInput(context.Background(), signedInput([]proto.InputEvent{{Type: "key", Key: "a", Action: "down"}}))
	if !strings.Contains(r.Rejected, "busy: command exec-running") {
		t.Fatalf("input must share exec gate: %+v", r)
	}
	s := a.handleScreen(context.Background(), signedScreen(0))
	if !strings.Contains(s.Rejected, "busy") {
		t.Fatalf("screen must share exec gate: %+v", s)
	}
	a.busy.Store(false)
	a.runningID.Store("")
}

func TestReadonlyInputRejectedScreenAllowed(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G'}
	cp := &opsCap{sup: hid.Support{Supported: true}, png: png, w: 1920, h: 1080}
	a, _ := newOpsAgent(t, policy.ModeReadonly, &opsHID{}, cp)
	r := a.handleInput(context.Background(), signedInput([]proto.InputEvent{{Type: "key", Key: "a", Action: "down"}}))
	if r.Rejected != "policy_readonly" {
		t.Fatalf("readonly input: %+v", r)
	}
	s := a.handleScreen(context.Background(), signedScreen(0))
	if s.Rejected != "" || s.ExitCode != 0 {
		t.Fatalf("readonly screen must pass: %+v", s)
	}
}

func TestInputBlocked(t *testing.T) {
	h := &opsHID{sup: hid.Support{Supported: true}, err: hid.ErrBlocked}
	a, _ := newOpsAgent(t, policy.ModeAuto, h, &opsCap{})
	r := a.handleInput(context.Background(), signedInput([]proto.InputEvent{{Type: "key", Key: "a", Action: "down"}}))
	if r.Rejected != "input_blocked" {
		t.Fatalf("blocked: %+v", r)
	}
}

func TestInputMidFailureInjectedSoFar(t *testing.T) {
	h := &opsHID{sup: hid.Support{Supported: true}, injected: 2, err: errors.New("xdotool gone")}
	a, _ := newOpsAgent(t, policy.ModeAuto, h, &opsCap{})
	ev, _ := inputspec.ParseEvents([]string{"key:a", "key:b", "key:c"})
	r := a.handleInput(context.Background(), signedInput(ev))
	if r.ExitCode != 1 || r.Injected != 2 || r.Rejected != "" {
		t.Fatalf("mid-failure must be a result, not reject: %+v", r)
	}
	if h.calls != 1 {
		t.Fatalf("must not retry, calls=%d", h.calls)
	}
}

func TestInputUnsupportedCaps(t *testing.T) {
	a, _ := newTestAgent(t, newFakeTransport(), policy.ModeAuto, func(o *Options) {
		o.Caps = opsCaps(t)
		o.Caps.Input = hid.Support{Supported: false, Reason: "wayland_unsupported"}
		o.HID = &opsHID{}
		o.Cap = &opsCap{}
	})
	r := a.handleInput(context.Background(), signedInput([]proto.InputEvent{{Type: "key", Key: "a", Action: "down"}}))
	if r.Rejected != "wayland_unsupported" {
		t.Fatalf("caps reason must pass through: %+v", r)
	}
}

func TestScreenUnknownMonitor(t *testing.T) {
	cp := &opsCap{sup: hid.Support{Supported: true}}
	a, _ := newOpsAgent(t, policy.ModeAuto, &opsHID{}, cp)
	s := a.handleScreen(context.Background(), signedScreen(5))
	if !strings.Contains(s.Rejected, "unknown_monitor") || cp.calls != 0 {
		t.Fatalf("unknown monitor: %+v calls=%d", s, cp.calls)
	}
}

func TestScreenTooLarge(t *testing.T) {
	cp := &opsCap{sup: hid.Support{Supported: true}, err: screencap.ErrScreenTooLarge}
	a, _ := newOpsAgent(t, policy.ModeAuto, &opsHID{}, cp)
	s := a.handleScreen(context.Background(), signedScreen(0))
	if s.Rejected != "screen_too_large" {
		t.Fatalf("too large: %+v", s)
	}
}

func TestScreenFullPNGNoTruncate(t *testing.T) {
	raw := make([]byte, 300000) // > proto.MaxOutputBytes: must NOT be truncated
	for i := range raw {
		raw[i] = byte(i)
	}
	cp := &opsCap{sup: hid.Support{Supported: true}, png: raw, w: 1920, h: 1080}
	a, auditPath := newOpsAgent(t, policy.ModeAuto, &opsHID{}, cp)
	s := a.handleScreen(context.Background(), signedScreen(0))
	if s.Rejected != "" {
		t.Fatalf("screen rejected: %+v", s)
	}
	got, err := base64.StdEncoding.DecodeString(s.PNG)
	if err != nil || len(got) != len(raw) {
		t.Fatalf("PNG truncated or corrupt: len=%d err=%v", len(got), err)
	}
	sum := sha256.Sum256(raw)
	if s.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("sha mismatch")
	}
	if !proto.VerifyScreenResult(testSecret, s) {
		t.Fatal("bad signature")
	}
	audit := auditContent(t, auditPath)
	if strings.Contains(audit, s.PNG) {
		t.Fatal("audit leaked base64 image")
	}
	if !strings.Contains(audit, "bytes=300000") {
		t.Fatalf("audit missing byte count: %s", audit)
	}
}

func TestShellModeRejectsOps(t *testing.T) {
	h := &opsHID{sup: hid.Support{Supported: true}}
	cp := &opsCap{sup: hid.Support{Supported: true}, png: []byte{0x89, 'P', 'N', 'G'}, w: 8, h: 8}
	a, _ := newTestAgent(t, newFakeTransport(), policy.ModeAuto, func(o *Options) {
		o.Caps = opsCaps(t)
		o.Caps.Mode = "shell"
		o.Caps.Input = hid.Support{Reason: "shell_mode"}
		o.Caps.Screen = caps.ScreenSupport{Support: hid.Support{Reason: "shell_mode"}}
		o.HID = h
		o.Cap = cp
	})
	r := a.handleInput(context.Background(), signedInput([]proto.InputEvent{{Type: "key", Key: "a", Action: "down"}}))
	if r.Rejected != "shell_mode" || h.calls != 0 {
		t.Fatalf("shell input must reject shell_mode without injection: %+v calls=%d", r, h.calls)
	}
	s := a.handleScreen(context.Background(), signedScreen(0))
	if s.Rejected != "shell_mode" || cp.calls != 0 {
		t.Fatalf("shell screen must reject shell_mode without capture: %+v calls=%d", s, cp.calls)
	}
}

func TestUnknownKindDropped(t *testing.T) {
	tr := newFakeTransport()
	a, auditPath := newTestAgent(t, tr, policy.ModeAuto, nil)
	err := a.handleEnvelope(context.Background(), transport.Envelope{Kind: transport.Kind("bogus"), Body: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("unknown kind must drop, not error: %v", err)
	}
	if len(tr.sent()) != 0 {
		t.Fatal("unknown kind must not produce a reply")
	}
	if !strings.Contains(auditContent(t, auditPath), "ERROR unknown envelope kind") {
		t.Fatal("audit missing ERROR drop line")
	}
}

func TestHandleEnvelopeInputRoundTrip(t *testing.T) {
	tr := newFakeTransport()
	h := &opsHID{sup: hid.Support{Supported: true}}
	a, _ := newTestAgent(t, tr, policy.ModeAuto, func(o *Options) {
		o.Caps = opsCaps(t)
		o.HID = h
		o.Cap = &opsCap{}
	})
	c := signedInput([]proto.InputEvent{{Type: "key", Key: "a", Action: "down"}})
	body, _ := json.Marshal(c)
	if err := a.handleEnvelope(context.Background(), transport.Envelope{Kind: transport.KindInput, Body: body}); err != nil {
		t.Fatal(err)
	}
	sent := tr.sent()
	if len(sent) != 1 || sent[0].Kind != transport.KindInputRes {
		t.Fatalf("want one input_result envelope, got %+v", sent)
	}
	var r proto.InputResult
	if err := json.Unmarshal(sent[0].Body, &r); err != nil {
		t.Fatal(err)
	}
	if r.ID != c.ID || r.Injected != 1 || !proto.VerifyInputResult(testSecret, r) {
		t.Fatalf("round trip result: %+v", r)
	}
}
