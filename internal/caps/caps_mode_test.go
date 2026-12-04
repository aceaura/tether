package caps

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/screencap"
)

type countingHID struct{ calls int }

func (f *countingHID) Probe() hid.Support {
	f.calls++
	return hid.Support{Supported: true, Backend: "fake"}
}
func (f *countingHID) Inject(context.Context, []proto.InputEvent, inputspec.Rect) (int, error) {
	return 0, nil
}

type countingCap struct{ calls int }

func (f *countingCap) Probe() (hid.Support, []screencap.Monitor) {
	f.calls++
	return hid.Support{Supported: true, Backend: "fake"}, nil
}
func (f *countingCap) Capture(context.Context, int, int) ([]byte, int, int, error) {
	return nil, 0, 0, nil
}

func TestProbeShellModeSkipsOps(t *testing.T) {
	h, cp := &countingHID{}, &countingCap{}
	c := Probe(context.Background(), Options{Mode: "shell", HID: h, Cap: cp})
	if c.Mode != "shell" {
		t.Fatalf("mode = %q, want shell", c.Mode)
	}
	if c.Input.Supported || c.Input.Reason != "shell_mode" {
		t.Fatalf("shell input must be unsupported/shell_mode: %+v", c.Input)
	}
	if c.Screen.Supported || c.Screen.Reason != "shell_mode" || len(c.Screen.Monitors) != 0 {
		t.Fatalf("shell screen must be unsupported/shell_mode: %+v", c.Screen)
	}
	if h.calls != 0 || cp.calls != 0 {
		t.Fatalf("ops backends must not be probed in shell mode: hid=%d cap=%d", h.calls, cp.calls)
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"mode":"shell"`) {
		t.Fatalf("manifest JSON missing mode: %s", b)
	}
}

func TestProbeDefaultModeGUI(t *testing.T) {
	c := Probe(context.Background(), Options{
		HID: fakeHID{hid.Support{Supported: true, Backend: "fake"}},
		Cap: fakeCap{hid.Support{Supported: true, Backend: "fake"}, nil},
	})
	if c.Mode != "gui" {
		t.Fatalf("empty Mode must default to gui, got %q", c.Mode)
	}
	if !c.Input.Supported || !c.Screen.Supported {
		t.Fatalf("gui mode must probe ops: input=%+v screen=%+v", c.Input, c.Screen)
	}
}
