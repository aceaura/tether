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

type fakeHID struct{ sup hid.Support }

func (f fakeHID) Probe() hid.Support { return f.sup }
func (f fakeHID) Inject(context.Context, []proto.InputEvent, inputspec.Rect) (int, error) {
	return 0, nil
}

type fakeCap struct {
	sup  hid.Support
	mons []screencap.Monitor
}

func (f fakeCap) Probe() (hid.Support, []screencap.Monitor) { return f.sup, f.mons }
func (f fakeCap) Capture(context.Context, int, int) ([]byte, int, int, error) {
	return nil, 0, 0, nil
}

func TestProbeOpsPassthrough(t *testing.T) {
	c := Probe(context.Background(), Options{
		HID: fakeHID{hid.Support{Supported: false, Backend: "xdotool", Reason: "wayland_unsupported"}},
		Cap: fakeCap{hid.Support{Supported: true, Backend: "scrot"}, []screencap.Monitor{{Index: 0, W: 800, H: 600, Primary: true}}},
	})
	if c.Input.Supported || c.Input.Reason != "wayland_unsupported" {
		t.Fatalf("input support must pass through: %+v", c.Input)
	}
	if !c.Screen.Supported || len(c.Screen.Monitors) != 1 || c.Screen.Monitors[0].W != 800 {
		t.Fatalf("screen support must pass through: %+v", c.Screen)
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"input"`, `"screen"`, `"monitors"`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("manifest JSON missing %s", key)
		}
	}
}
