//go:build linux

package hid

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
)

type runner func(ctx context.Context, name string, args ...string) error

func execRunner(ctx context.Context, name string, args ...string) error {
	return exec.CommandContext(ctx, name, args...).Run()
}

var x11Buttons = map[string]string{"left": "1", "middle": "2", "right": "3"}

func keySym(name string) (string, bool) {
	if d, ok := inputspec.LookupKey(name); ok {
		return d.XKeysym, true
	}
	if d, ok := inputspec.LookupMod(name); ok {
		return d.XKeysym, true
	}
	return "", false
}

// argvFor renders one atomic event as an xdotool invocation.
func argvFor(e proto.InputEvent) ([]string, error) {
	switch e.Type {
	case "key":
		sym, ok := keySym(e.Key)
		if !ok {
			return nil, fmt.Errorf("unknown key %q", e.Key)
		}
		return []string{"key", "--clearmodifiers", sym}, nil
	case "text":
		return []string{"type", "--clearmodifiers", "--delay", "0", "--", e.Text}, nil
	case "mouse_move":
		return []string{"mousemove", strconv.Itoa(e.X), strconv.Itoa(e.Y)}, nil
	case "mouse_button":
		btn, ok := x11Buttons[e.Button]
		if !ok {
			return nil, fmt.Errorf("unknown button %q", e.Button)
		}
		if e.Action == "down" {
			return []string{"mousedown", btn}, nil
		}
		return []string{"mouseup", btn}, nil
	case "wheel":
		var args []string
		appendClicks := func(btn string, n int) {
			if n > 0 {
				args = append(args, "click", "--repeat", strconv.Itoa(n), btn)
			}
		}
		if e.DY > 0 {
			appendClicks("4", e.DY)
		} else {
			appendClicks("5", -e.DY)
		}
		if e.DX > 0 {
			appendClicks("7", e.DX)
		} else {
			appendClicks("6", -e.DX)
		}
		if len(args) == 0 {
			return nil, fmt.Errorf("zero wheel delta")
		}
		return args, nil
	}
	return nil, fmt.Errorf("unknown event type %q", e.Type)
}

type linuxBackend struct{ run runner }

func Default() Backend { return linuxBackend{run: execRunner} }

func (linuxBackend) Probe() Support {
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return Support{Supported: false, Backend: "xdotool", Reason: "wayland_unsupported"}
	}
	if os.Getenv("DISPLAY") == "" {
		return Support{Supported: false, Backend: "xdotool", Reason: "no_display"}
	}
	if _, err := exec.LookPath("xdotool"); err != nil {
		return Support{Supported: false, Backend: "xdotool", Reason: "xdotool_missing"}
	}
	return Support{Supported: true, Backend: "xdotool"}
}

func (b linuxBackend) Inject(ctx context.Context, ev []proto.InputEvent, _ inputspec.Rect) (int, error) {
	injected := 0
	for _, e := range ev {
		args, err := argvFor(e)
		if err != nil {
			return injected, fmt.Errorf("inject_failed:%d: %w", injected, err)
		}
		// A wheel event may carry both axes: run each click group in order.
		for len(args) > 0 {
			group := args
			if args[0] == "click" {
				group = args[:4]
				args = args[4:]
			} else {
				args = nil
			}
			if err := b.run(ctx, "xdotool", group...); err != nil {
				return injected, fmt.Errorf("inject_failed:%d: xdotool %v: %w", injected, group, err)
			}
		}
		injected++
	}
	return injected, nil
}
