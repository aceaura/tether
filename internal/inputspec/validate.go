package inputspec

import (
	"fmt"
	"unicode/utf8"

	"github.com/aceaura/tether/internal/proto"
)

// Rect is the virtual-screen rectangle in absolute pixels (may start negative).
type Rect struct{ X, Y, W, H int }

// UnionRect returns the bounding box of rects; empty input yields zero Rect,
// which Validate treats as "bounds unknown" and skips coordinate checks.
func UnionRect(rects []Rect) Rect {
	if len(rects) == 0 {
		return Rect{}
	}
	minX, minY := rects[0].X, rects[0].Y
	maxX, maxY := rects[0].X+rects[0].W, rects[0].Y+rects[0].H
	for _, r := range rects[1:] {
		if r.X < minX {
			minX = r.X
		}
		if r.Y < minY {
			minY = r.Y
		}
		if r.X+r.W > maxX {
			maxX = r.X + r.W
		}
		if r.Y+r.H > maxY {
			maxY = r.Y + r.H
		}
	}
	return Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

// MaxWheelDelta bounds one wheel event's |DY|/|DX| (design: abuse guard).
const MaxWheelDelta = 120

// Validate rejects the whole batch on the first illegal event; no injection
// happens for a rejected batch (requirement 2.3/2.4).
func Validate(ev []proto.InputEvent, vr Rect) error {
	if len(ev) > proto.MaxInputEvents {
		return fmt.Errorf("input_too_large: %d events > %d", len(ev), proto.MaxInputEvents)
	}
	runes := 0
	for _, e := range ev {
		if e.Type == "text" {
			runes += utf8.RuneCountInString(e.Text)
		}
	}
	if runes > proto.MaxInputTextRunes {
		return fmt.Errorf("input_too_large: %d text runes > %d", runes, proto.MaxInputTextRunes)
	}
	for i, e := range ev {
		if err := validateOne(e, vr); err != nil {
			return fmt.Errorf("input_invalid: event %d: %w", i, err)
		}
	}
	return nil
}

func validateOne(e proto.InputEvent, vr Rect) error {
	switch e.Type {
	case "key":
		if e.Action != "down" && e.Action != "up" {
			return fmt.Errorf("bad key action %q", e.Action)
		}
		if !IsKeyName(e.Key) {
			return fmt.Errorf("unknown key %q", e.Key)
		}
		if len(e.Mods) != 0 {
			return fmt.Errorf("atomic key event must not carry mods")
		}
	case "text":
		if e.Text == "" {
			return fmt.Errorf("empty text event")
		}
	case "mouse_move":
		if vr.W > 0 && vr.H > 0 {
			if e.X < vr.X || e.X >= vr.X+vr.W || e.Y < vr.Y || e.Y >= vr.Y+vr.H {
				return fmt.Errorf("coordinate %d,%d outside virtual screen %d,%d %dx%d", e.X, e.Y, vr.X, vr.Y, vr.W, vr.H)
			}
		}
	case "mouse_button":
		switch e.Button {
		case "left", "right", "middle":
		default:
			return fmt.Errorf("unknown button %q", e.Button)
		}
		if e.Action != "down" && e.Action != "up" {
			return fmt.Errorf("bad button action %q", e.Action)
		}
	case "wheel":
		if e.DY == 0 && e.DX == 0 {
			return fmt.Errorf("zero wheel delta")
		}
		if abs(e.DY) > MaxWheelDelta || abs(e.DX) > MaxWheelDelta {
			return fmt.Errorf("wheel delta %d,%d exceeds %d", e.DY, e.DX, MaxWheelDelta)
		}
	default:
		return fmt.Errorf("unknown event type %q", e.Type)
	}
	return nil
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
