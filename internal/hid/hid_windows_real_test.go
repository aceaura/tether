//go:build windows

package hid

import (
	"context"
	"os"
	"testing"

	"github.com/aceaura/tether/internal/proto"
)

// TestRealSendInputShift injects a harmless shift down/up pair through the
// real user32 SendInput. Opt-in only: it touches the live desktop.
func TestRealSendInputShift(t *testing.T) {
	if os.Getenv("TETHER_REAL_OPS") != "1" {
		t.Skip("set TETHER_REAL_OPS=1 to run real API tests")
	}
	b := Default()
	if sup := b.Probe(); !sup.Supported {
		t.Fatalf("probe unsupported: %+v", sup)
	}
	ev := []proto.InputEvent{
		{Type: "key", Key: "shift", Action: "down"},
		{Type: "key", Key: "shift", Action: "up"},
	}
	n, err := b.Inject(context.Background(), ev, virtualRect())
	if err != nil {
		t.Fatalf("real SendInput: %v", err)
	}
	if n != len(ev) {
		t.Fatalf("injected=%d want %d", n, len(ev))
	}
}
