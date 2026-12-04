package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/agentcore"
	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/screencap"
	"github.com/aceaura/tether/internal/transport/stub"
)

type daemonHID struct{}

func (daemonHID) Probe() hid.Support { return hid.Support{Supported: true, Backend: "fake"} }
func (daemonHID) Inject(_ context.Context, ev []proto.InputEvent, _ inputspec.Rect) (int, error) {
	return len(ev), nil
}

type daemonCap struct{ png []byte }

func (d daemonCap) Probe() (hid.Support, []screencap.Monitor) {
	return hid.Support{Supported: true, Backend: "fake"},
		[]screencap.Monitor{{Index: 0, W: 1920, H: 1080, Primary: true}}
}
func (d daemonCap) Capture(context.Context, int) ([]byte, int, int, error) {
	return d.png, 1920, 1080, nil
}

func opsOptions(png []byte) func(*agentcore.Options) {
	return func(o *agentcore.Options) {
		o.HID = daemonHID{}
		o.Cap = daemonCap{png: png}
		o.Caps.Input = hid.Support{Supported: true, Backend: "fake"}
		o.Caps.Screen = caps.ScreenSupport{
			Support:  hid.Support{Supported: true, Backend: "fake"},
			Monitors: []screencap.Monitor{{Index: 0, W: 1920, H: 1080, Primary: true}},
		}
	}
}

func inputAs(c *Client, target, client string, ev []proto.InputEvent) (proto.InputResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var res proto.InputResult
	err := c.Call(ctx, "input", map[string]any{"target": target, "events": ev, "client": client}, &res)
	return res, err
}

func screenAs(c *Client, target, client string, monitor int) (proto.ScreenResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var res proto.ScreenResult
	err := c.Call(ctx, "screen", map[string]any{"target": target, "monitor": monitor, "client": client}, &res)
	return res, err
}

func TestOpsRoundTrip(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	png := []byte{0x89, 'P', 'N', 'G', 1, 2, 3}
	code, _ := startAgentOpt(t, r, opsOptions(png))
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	ev, err := inputspec.ParseEvents([]string{"key:ctrl+a", "mouse:move:10,20"})
	if err != nil {
		t.Fatal(err)
	}
	ir, err := inputAs(c, "lab", "harness", ev)
	if err != nil {
		t.Fatalf("input rpc: %v", err)
	}
	if ir.Rejected != "" || ir.ExitCode != 0 || ir.Injected != len(ev) {
		t.Fatalf("input result: %+v", ir)
	}

	sr, err := screenAs(c, "lab", "harness", 0)
	if err != nil {
		t.Fatalf("screen rpc: %v", err)
	}
	if sr.Rejected != "" || sr.Width != 1920 || sr.Height != 1080 {
		t.Fatalf("screen result: %+v", sr)
	}
	raw, err := base64.StdEncoding.DecodeString(sr.PNG)
	if err != nil || string(raw) != string(png) {
		t.Fatalf("png round trip: %v", err)
	}
	sum := sha256.Sum256(png)
	if sr.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("sha mismatch")
	}
}

func TestOpsHoldBlocksOtherClient(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code, _ := startAgentOpt(t, r, opsOptions([]byte{1}))
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())
	holdRPC(t, c, "lab", "harness-A", 0)

	_, err := inputAs(c, "lab", "harness-B", []proto.InputEvent{{Type: "key", Key: "a", Action: "down"}})
	requireHeld(t, err)
	_, err = screenAs(c, "lab", "harness-B", 0)
	requireHeld(t, err)
}

func TestOpsOffline(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code, stopAgent := startAgentOpt(t, r, opsOptions([]byte{1}))
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	// The agent exits (BYE): the session stays in the pool but is marked
	// closed, which must map to offline (not no_session).
	stopAgent()
	time.Sleep(200 * time.Millisecond)
	_, err := screenAs(c, "lab", "harness", 0)
	var re *RPCError
	if !errors.As(err, &re) || re.Code != CodeOffline {
		t.Fatalf("offline screen must map to offline, got %v", err)
	}
}

// TestScreenLargeReassembly pushes a MaxScreenBytes raw PNG (256 KiB,
// ≈341 KiB base64 envelope) through the stub relay's chunk/reassemble path
// and asserts byte integrity.
func TestScreenLargeReassembly(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	raw := make([]byte, proto.MaxScreenBytes)
	for i := range raw {
		raw[i] = byte(i * 7)
	}
	r := stub.NewRelay(t)
	code, _ := startAgentOpt(t, r, opsOptions(raw))
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	sr, err := screenAs(c, "lab", "harness", 0)
	if err != nil {
		t.Fatalf("large screen rpc: %v", err)
	}
	got, err := base64.StdEncoding.DecodeString(sr.PNG)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(raw) {
		t.Fatalf("reassembled %d bytes, want %d", len(got), len(raw))
	}
	sum := sha256.Sum256(got)
	if hex.EncodeToString(sum[:]) != sr.SHA256 {
		t.Fatal("reassembled image sha mismatch")
	}
}
