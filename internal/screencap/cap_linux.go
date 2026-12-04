//go:build linux

package screencap

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/tether/internal/hid"
)

type runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

type candidate struct {
	name    string
	capture func(tmp string) []string
}

var candidates = []candidate{
	{"scrot", func(tmp string) []string { return []string{"--overwrite", tmp} }},
	{"import", func(tmp string) []string { return []string{"-window", "root", tmp} }},
	{"gnome-screenshot", func(tmp string) []string { return []string{"-f", tmp} }},
	{"xfce4-screenshooter", func(tmp string) []string { return []string{"-f", "-s", tmp} }},
}

type linuxBackend struct{ run runner }

func platformDefault() Backend { return linuxBackend{run: execRunner} }

func (b linuxBackend) probeTool() (candidate, bool) {
	for _, c := range candidates {
		if _, err := exec.LookPath(c.name); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := b.run(ctx, c.name, "--version")
		cancel()
		if err == nil {
			return c, true
		}
	}
	return candidate{}, false
}

func (b linuxBackend) Probe() (hid.Support, []Monitor) {
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return hid.Support{Supported: false, Backend: "x11", Reason: "wayland_unsupported"}, nil
	}
	if os.Getenv("DISPLAY") == "" {
		return hid.Support{Supported: false, Backend: "x11", Reason: "no_display"}, nil
	}
	c, ok := b.probeTool()
	if !ok {
		return hid.Support{Supported: false, Backend: "x11", Reason: "screenshot_tool_missing"}, nil
	}
	mons := []Monitor{{Index: 0, Primary: true}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	out, err := b.run(ctx, "xdotool", "getdisplaygeometry")
	cancel()
	if err == nil {
		fields := strings.Fields(string(out))
		if len(fields) == 2 {
			w, e1 := strconv.Atoi(fields[0])
			h, e2 := strconv.Atoi(fields[1])
			if e1 == nil && e2 == nil {
				mons[0].W, mons[0].H = w, h
			}
		}
	}
	return hid.Support{Supported: true, Backend: c.name}, mons
}

func (b linuxBackend) Capture(ctx context.Context, monitor, _ int) ([]byte, int, int, error) {
	sup, mons := b.Probe()
	if !sup.Supported {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: %s", sup.Reason)
	}
	if monitor < 0 || monitor >= len(mons) {
		return nil, 0, 0, ErrUnknownMonitor
	}
	c, ok := b.probeTool()
	if !ok {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: screenshot_tool_missing")
	}
	f, err := os.CreateTemp("", "tether-screen-*.png")
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: %w", err)
	}
	name := f.Name()
	_ = f.Close()
	defer os.Remove(name)

	if _, err := b.run(ctx, c.name, c.capture(name)...); err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: %s: %w", c.name, err)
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
