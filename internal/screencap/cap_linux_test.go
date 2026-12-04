//go:build linux

package screencap

import (
	"context"
	"errors"
	"testing"
)

func TestLinuxProbeReasons(t *testing.T) {
	b := linuxBackend{run: func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("tool unavailable")
	}}
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("DISPLAY", ":0")
	if sup, _ := b.Probe(); sup.Supported || sup.Reason != "wayland_unsupported" {
		t.Fatalf("wayland probe: %+v", sup)
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")
	if sup, _ := b.Probe(); sup.Supported || sup.Reason != "no_display" {
		t.Fatalf("no display probe: %+v", sup)
	}
	t.Setenv("DISPLAY", ":0")
	if sup, _ := b.Probe(); sup.Supported || sup.Reason != "screenshot_tool_missing" {
		t.Fatalf("tool missing probe: %+v", sup)
	}
	if _, _, _, err := b.Capture(context.Background(), 0, 0); err == nil {
		t.Fatal("capture without tools must fail")
	}
}
