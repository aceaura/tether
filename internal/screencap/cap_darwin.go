//go:build darwin

package screencap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/tether/internal/hid"
)

// jxaMonitors reports pixel rects (NSScreen frames are points, bottom-left
// origin) plus the screen-recording preflight in one osascript run.
const jxaMonitors = `
ObjC.import('AppKit');
var trusted = true;
try { ObjC.import('CoreGraphics'); trusted = $.CGPreflightScreenCaptureAccess(); } catch (e) {}
var screens = $.NSScreen.screens;
var mh = screens.objectAtIndex(0).frame.size.height;
var out = [];
for (var i = 0; i < screens.count; i++) {
  var s = screens.objectAtIndex(i);
  var f = s.frame, sf = s.backingScaleFactor;
  out.push({x: Math.round(f.origin.x * sf), y: Math.round((mh - f.origin.y - f.size.height) * sf),
            w: Math.round(f.size.width * sf), h: Math.round(f.size.height * sf), primary: i === 0});
}
JSON.stringify({trusted: trusted, monitors: out});
`

type darwinBackend struct{}

func platformDefault() Backend { return darwinBackend{} }

func runJXA(script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", script).Output()
}

func (darwinBackend) Probe() (hid.Support, []Monitor) {
	out, err := runJXA(jxaMonitors)
	if err != nil {
		return hid.Support{Supported: false, Backend: "screencapture", Reason: "osascript_missing"}, nil
	}
	var parsed struct {
		Trusted  bool      `json:"trusted"`
		Monitors []Monitor `json:"monitors"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &parsed) != nil {
		return hid.Support{Supported: false, Backend: "screencapture", Reason: "probe_parse_failed"}, nil
	}
	if !parsed.Trusted {
		return hid.Support{Supported: false, Backend: "screencapture", Reason: "screen_recording_denied"}, nil
	}
	for i := range parsed.Monitors {
		parsed.Monitors[i].Index = i
	}
	return hid.Support{Supported: true, Backend: "screencapture"}, parsed.Monitors
}

func (b darwinBackend) Capture(ctx context.Context, monitor, _ int) ([]byte, int, int, error) {
	_, mons := b.Probe()
	if monitor < 0 || monitor >= len(mons) {
		return nil, 0, 0, ErrUnknownMonitor
	}
	f, err := os.CreateTemp("", "tether-screen-*.png")
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: %w", err)
	}
	name := f.Name()
	_ = f.Close()
	defer os.Remove(name)

	cmd := exec.CommandContext(ctx, "screencapture", "-x", "-D", strconv.Itoa(monitor+1), "-t", "png", name)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if strings.Contains(stderr.String(), "could not create image") {
			return nil, 0, 0, fmt.Errorf("screen_recording_denied: %s", strings.TrimSpace(stderr.String()))
		}
		return nil, 0, 0, fmt.Errorf("screen_unavailable: screencapture: %w", err)
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: %w", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: png decode: %w", err)
	}
	return raw, cfg.Width, cfg.Height, nil
}
