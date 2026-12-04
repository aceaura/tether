//go:build linux

package hid

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/inputspec"
)

type recordingRunner struct {
	calls   [][]string
	failAt  int
	failErr error
}

func (r *recordingRunner) run(_ context.Context, name string, args ...string) error {
	r.calls = append(r.calls, append([]string{name}, args...))
	if r.failAt >= 0 && len(r.calls) == r.failAt {
		return r.failErr
	}
	return nil
}

func TestInjectArgvSequence(t *testing.T) {
	ev, err := inputspec.ParseEvents([]string{"key:ctrl+a", "text:hi", "mouse:move:1,2", "mouse:click:left", "wheel:-2,1"})
	if err != nil {
		t.Fatal(err)
	}
	r := &recordingRunner{failAt: -1}
	b := linuxBackend{run: r.run}
	n, err := b.Inject(context.Background(), ev, inputspec.Rect{})
	if err != nil {
		t.Fatal(err)
	}
	if n != len(ev) {
		t.Fatalf("injected=%d want %d", n, len(ev))
	}
	want := [][]string{
		{"xdotool", "key", "--clearmodifiers", "Control_L"},
		{"xdotool", "key", "--clearmodifiers", "a"},
		{"xdotool", "key", "--clearmodifiers", "a"},
		{"xdotool", "key", "--clearmodifiers", "Control_L"},
		{"xdotool", "type", "--clearmodifiers", "--delay", "0", "--", "hi"},
		{"xdotool", "mousemove", "1", "2"},
		{"xdotool", "mousedown", "1"},
		{"xdotool", "mouseup", "1"},
		{"xdotool", "click", "--repeat", "2", "5"},
		{"xdotool", "click", "--repeat", "1", "7"},
	}
	if !reflect.DeepEqual(r.calls, want) {
		t.Fatalf("argv sequence:\n got %v\nwant %v", r.calls, want)
	}
}

func TestInjectMidFailure(t *testing.T) {
	ev, _ := inputspec.ParseEvents([]string{"key:a", "key:b", "key:c"})
	boom := errors.New("xdotool gone")
	r := &recordingRunner{failAt: 2, failErr: boom}
	b := linuxBackend{run: r.run}
	n, err := b.Inject(context.Background(), ev, inputspec.Rect{})
	if n != 1 || err == nil || !strings.Contains(err.Error(), "inject_failed:1") {
		t.Fatalf("mid-failure: n=%d err=%v", n, err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("must stop at failure, calls=%d", len(r.calls))
	}
}

func TestProbeReasons(t *testing.T) {
	b := linuxBackend{}
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if s := b.Probe(); s.Supported || s.Reason != "wayland_unsupported" {
		t.Fatalf("wayland: %+v", s)
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")
	if s := b.Probe(); s.Supported || s.Reason != "no_display" {
		t.Fatalf("no display: %+v", s)
	}
	t.Setenv("DISPLAY", ":0")
	if s := b.Probe(); s.Supported || s.Reason != "xdotool_missing" {
		t.Fatalf("xdotool missing in test env: %+v", s)
	}
}
