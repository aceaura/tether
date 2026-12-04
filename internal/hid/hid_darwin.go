//go:build darwin

package hid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
)

// JXA event type constants (CGEventType) and modifier flag masks.
const (
	jxaLeftMouseDown  = 1
	jxaLeftMouseUp    = 2
	jxaRightMouseDown = 3
	jxaRightMouseUp   = 4
	jxaOtherMouseDown = 25
	jxaOtherMouseUp   = 26
	jxaMouseMoved     = 5
)

var macModFlags = map[string]uint32{
	"shift": 1 << 17,
	"ctrl":  1 << 18,
	"alt":   1 << 19,
	"win":   1 << 20, // cmd on macOS
}

func macButtonType(button, action string) (int, error) {
	down := action == "down"
	switch button {
	case "left":
		if down {
			return jxaLeftMouseDown, nil
		}
		return jxaLeftMouseUp, nil
	case "right":
		if down {
			return jxaRightMouseDown, nil
		}
		return jxaRightMouseUp, nil
	case "middle":
		if down {
			return jxaOtherMouseDown, nil
		}
		return jxaOtherMouseUp, nil
	}
	return 0, fmt.Errorf("unknown button %q", button)
}

func jxaString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		case '\n':
			b.WriteString("\\n")
		case '\r':
			b.WriteString("\\r")
		case '\t':
			b.WriteString("\\t")
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, "\\u%04x", r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// buildScript renders the whole batch as one JXA program. Pixels are converted
// to points via the main screen backingScaleFactor; modifier state is tracked
// and applied with CGEventSetFlags so combos take effect.
func buildScript(ev []proto.InputEvent) string {
	var b strings.Builder
	b.WriteString("ObjC.import('CoreGraphics');\n")
	b.WriteString("var sf = $.NSScreen.mainScreen.backingScaleFactor;\n")
	b.WriteString("ObjC.import('AppKit');\n")
	b.WriteString("var flags = 0, injected = 0, mx = 0, my = 0;\n")
	b.WriteString("function post(e) { $.CGEventSetFlags(e, flags); $.CGEventPost(0, e); injected++; }\n")
	for _, e := range ev {
		switch e.Type {
		case "key":
			d, ok := keyDefMac(e.Key)
			if !ok {
				continue
			}
			down := e.Action == "down"
			fmt.Fprintf(&b, "post($.CGEventCreateKeyboardEvent(null, %d, %t));\n", d.MacKeyCode, down)
			if mask, isMod := macModFlags[e.Key]; isMod {
				if down {
					fmt.Fprintf(&b, "flags |= %d;\n", mask)
				} else {
					fmt.Fprintf(&b, "flags &= ~%d;\n", mask)
				}
			}
		case "text":
			fmt.Fprintf(&b, "var t = %s; var u = [];\n", jxaString(e.Text))
			b.WriteString("for (var i = 0; i < t.length; i++) { var c = t.charCodeAt(i); u.push(c); }\n")
			b.WriteString("var d = $.CGEventCreateKeyboardEvent(null, 0, true);\n")
			b.WriteString("$.CGEventKeyboardSetUnicodeString(d, u.length, u);\n")
			b.WriteString("post(d); post($.CGEventCreateKeyboardEvent(null, 0, false));\n")
		case "mouse_move":
			fmt.Fprintf(&b, "mx = %d / sf; my = %d / sf;\n", e.X, e.Y)
			fmt.Fprintf(&b, "post($.CGEventCreateMouseEvent(null, %d, $.CGPointMake(mx, my), 0));\n", jxaMouseMoved)
		case "mouse_button":
			t, err := macButtonType(e.Button, e.Action)
			if err != nil {
				continue
			}
			btn := 0
			if e.Button == "right" {
				btn = 1
			} else if e.Button == "middle" {
				btn = 2
			}
			fmt.Fprintf(&b, "post($.CGEventCreateMouseEvent(null, %d, $.CGPointMake(mx, my), %d));\n", t, btn)
		case "wheel":
			fmt.Fprintf(&b, "post($.CGEventCreateScrollWheelEvent(null, 1, 2, %d, %d));\n", e.DY, e.DX)
		}
	}
	b.WriteString("JSON.stringify({injected: injected});\n")
	return b.String()
}

func keyDefMac(name string) (inputspec.KeyDef, bool) {
	if d, ok := inputspec.LookupKey(name); ok {
		return d, true
	}
	return inputspec.LookupMod(name)
}

type darwinBackend struct{}

func Default() Backend { return darwinBackend{} }

func (darwinBackend) Probe() Support {
	if _, err := exec.LookPath("osascript"); err != nil {
		return Support{Supported: false, Backend: "jxa", Reason: "osascript_missing"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e",
		"ObjC.import('ApplicationServices'); JSON.stringify({trusted: $.AXIsProcessTrusted()});").Output()
	if err != nil {
		return Support{Supported: false, Backend: "jxa", Reason: "probe_failed"}
	}
	var p struct {
		Trusted bool `json:"trusted"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &p) != nil {
		return Support{Supported: false, Backend: "jxa", Reason: "probe_parse_failed"}
	}
	if !p.Trusted {
		return Support{Supported: false, Backend: "jxa", Reason: "accessibility_denied"}
	}
	return Support{Supported: true, Backend: "jxa"}
}

func (darwinBackend) Inject(ctx context.Context, ev []proto.InputEvent, _ inputspec.Rect) (int, error) {
	cmd := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", buildScript(ev))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("inject_failed:0: osascript: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var p struct {
		Injected int `json:"injected"`
	}
	if json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &p) != nil {
		return 0, fmt.Errorf("inject_failed:0: bad osascript output %q", stdout.String())
	}
	return p.Injected, nil
}
