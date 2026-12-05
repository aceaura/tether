package agentcore

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/policy"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/screencap"
	"github.com/aceaura/tether/internal/thumb"
)

// opTimeout clamps an op timeout to the input/screen contract (30s default,
// 60s max), distinct from the exec command contract.
func opTimeout(t int) int {
	if t <= 0 {
		return proto.DefaultOpTimeout
	}
	if t > proto.MaxOpTimeout {
		return proto.MaxOpTimeout
	}
	return t
}

func (a *Agent) virtualRect() inputspec.Rect {
	rects := make([]inputspec.Rect, 0, len(a.caps.Screen.Monitors))
	for _, m := range a.caps.Screen.Monitors {
		rects = append(rects, inputspec.Rect{X: m.X, Y: m.Y, W: m.W, H: m.H})
	}
	return inputspec.UnionRect(rects)
}

// handleInput runs the ops chain (design §10.2 ops variant). Empty-ID result
// means dropped (duplicate / failed verification).
func (a *Agent) handleInput(ctx context.Context, c proto.Input) proto.InputResult {
	if a.dedupe.Seen(c.ID) {
		return proto.InputResult{}
	}
	if err := proto.VerifyInput(a.secret, c); err != nil {
		a.audit.Logf("REJECTED id=%s reason=%q", c.ID, err.Error())
		return proto.InputResult{}
	}
	release, busyReason := a.acquireGate(c.ID)
	if busyReason != "" {
		return a.rejectInput(c.ID, busyReason)
	}
	defer release()

	if !a.caps.Input.Supported {
		return a.rejectInput(c.ID, reasonOr(a.caps.Input.Reason, "input_unsupported"))
	}
	vr := a.virtualRect()
	if err := inputspec.Validate(c.Events, vr); err != nil {
		return a.rejectInput(c.ID, err.Error())
	}
	summary := inputspec.AuditSummary(c.Events)
	if a.pol.Mode() == policy.ModeConfirm {
		summary = inputspec.Summary(c.Events)
	}
	purpose := proto.ClampPurpose(c.Purpose)
	if d := a.pol.CheckOp(ctx, policy.Op{Kind: "input", Summary: summary}); !d.Allow {
		return a.rejectInput(c.ID, d.Reason)
	}

	start := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(opTimeout(c.Timeout))*time.Second)
	defer cancel()
	injected, err := a.hidB.Inject(runCtx, c.Events, vr)
	if err != nil {
		switch {
		case errors.Is(err, hid.ErrBlocked):
			return a.rejectInput(c.ID, "input_blocked")
		case injected > 0:
			// Mid-batch failure: report what got in, never retry (req 2.7).
			res := proto.InputResult{
				ID: c.ID, TS: time.Now().Unix(), ExitCode: 1, Injected: injected,
				DurationMs: time.Since(start).Milliseconds(),
			}
			proto.SignInputResult(a.secret, &res)
			a.audit.Logf("EXEC input id=%s injected=%d dur=%dms failed=%q purpose=%q\n  %s",
				c.ID, injected, res.DurationMs, err.Error(), purpose, inputspec.AuditSummary(c.Events))
			a.touchIdle()
			return res
		default:
			return a.rejectInput(c.ID, fmt.Sprintf("inject_failed:0: %v", err))
		}
	}
	res := proto.InputResult{
		ID: c.ID, TS: time.Now().Unix(), ExitCode: 0, Injected: injected,
		DurationMs: time.Since(start).Milliseconds(),
	}
	proto.SignInputResult(a.secret, &res)
	a.audit.Logf("EXEC input id=%s injected=%d dur=%dms purpose=%q\n  %s",
		res.ID, res.Injected, res.DurationMs, purpose, inputspec.AuditSummary(c.Events))
	a.touchIdle()
	return res
}

func (a *Agent) rejectInput(id, reason string) proto.InputResult {
	res := proto.InputResult{ID: id, TS: time.Now().Unix(), ExitCode: -1, Rejected: reason}
	proto.SignInputResult(a.secret, &res)
	a.audit.Logf("REJECTED id=%s reason=%q", id, reason)
	a.touchIdle()
	return res
}

// handleScreen captures one full PNG. The result never goes through
// proto.Truncate: the image must arrive whole (requirement 1.4/6.2).
func (a *Agent) handleScreen(ctx context.Context, c proto.Screen) proto.ScreenResult {
	if a.dedupe.Seen(c.ID) {
		return proto.ScreenResult{}
	}
	if err := proto.VerifyScreen(a.secret, c); err != nil {
		a.audit.Logf("REJECTED id=%s reason=%q", c.ID, err.Error())
		return proto.ScreenResult{}
	}
	if c.Level < 0 || c.Level > proto.MaxScreenLevel {
		return a.rejectScreen(c.ID, "invalid_level")
	}
	release, busyReason := a.acquireGate(c.ID)
	if busyReason != "" {
		return a.rejectScreen(c.ID, busyReason)
	}
	defer release()

	if !a.caps.Screen.Supported {
		return a.rejectScreen(c.ID, reasonOr(a.caps.Screen.Reason, "screen_unavailable"))
	}
	mons := a.caps.Screen.Monitors
	if c.Monitor < 0 || c.Monitor >= len(mons) {
		idx := make([]string, 0, len(mons))
		for _, m := range mons {
			idx = append(idx, fmt.Sprintf("%d(%dx%d)", m.Index, m.W, m.H))
		}
		return a.rejectScreen(c.ID, fmt.Sprintf("unknown_monitor: available %s", strings.Join(idx, ", ")))
	}
	if d := a.pol.CheckOp(ctx, policy.Op{Kind: "screen", Summary: fmt.Sprintf("screen monitor %d level %d", c.Monitor, c.Level)}); !d.Allow {
		return a.rejectScreen(c.ID, d.Reason)
	}

	start := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(opTimeout(c.Timeout))*time.Second)
	defer cancel()
	pngBytes, w, h, err := a.capB.Capture(runCtx, c.Monitor, c.Level)
	if err != nil {
		switch {
		case errors.Is(err, screencap.ErrScreenTooLarge):
			return a.rejectScreen(c.ID, "screen_too_large")
		case errors.Is(err, screencap.ErrUnknownMonitor):
			return a.rejectScreen(c.ID, "unknown_monitor")
		default:
			return a.rejectScreen(c.ID, fmt.Sprintf("screen_unavailable: %v", err))
		}
	}
	sum := sha256.Sum256(pngBytes)
	res := proto.ScreenResult{
		ID: c.ID, TS: time.Now().Unix(), ExitCode: 0,
		PNG:        base64.StdEncoding.EncodeToString(pngBytes),
		SHA256:     hex.EncodeToString(sum[:]),
		Width:      w,
		Height:     h,
		Monitor:    c.Monitor,
		Level:      c.Level,
		DurationMs: time.Since(start).Milliseconds(),
	}
	proto.SignScreenResult(a.secret, &res)
	thumbPath := ""
	if p, terr := thumb.Save(pngBytes, config.ScreenDir(), res.SHA256[:12]); terr == nil {
		thumbPath = p
	}
	a.audit.Logf("EXEC screen id=%s level=%d bytes=%d sha=%.12s %dx%d monitor=%d dur=%dms thumb=%q",
		res.ID, c.Level, len(pngBytes), res.SHA256, w, h, c.Monitor, res.DurationMs, thumbPath)
	a.touchIdle()
	return res
}

func (a *Agent) rejectScreen(id, reason string) proto.ScreenResult {
	res := proto.ScreenResult{ID: id, TS: time.Now().Unix(), ExitCode: -1, Rejected: reason}
	proto.SignScreenResult(a.secret, &res)
	a.audit.Logf("REJECTED id=%s reason=%q", id, reason)
	a.touchIdle()
	return res
}

func reasonOr(reason, fallback string) string {
	if reason == "" {
		return fallback
	}
	return reason
}
