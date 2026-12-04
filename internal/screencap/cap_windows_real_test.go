//go:build windows

package screencap

import (
	"bytes"
	"context"
	"image/png"
	"os"
	"testing"

	"github.com/aceaura/tether/internal/proto"
)

// TestRealCapturePrimary captures the primary monitor through real gdi32
// BitBlt and decodes the PNG. Uses the raw platform backend (not Default) so
// the full-resolution assertion holds regardless of the size preset.
// Opt-in only: it reads the live desktop.
func TestRealCapturePrimary(t *testing.T) {
	if os.Getenv("TETHER_REAL_OPS") != "1" {
		t.Skip("set TETHER_REAL_OPS=1 to run real API tests")
	}
	b := platformDefault()
	sup, mons := b.Probe()
	if !sup.Supported {
		t.Fatalf("probe unsupported: %+v", sup)
	}
	if len(mons) == 0 {
		t.Fatal("no monitors reported")
	}
	raw, w, h, err := b.Capture(context.Background(), 0, 3)
	if err != nil {
		t.Fatalf("real capture: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png decode: %v", err)
	}
	bd := img.Bounds()
	if bd.Dx() != w || bd.Dy() != h {
		t.Fatalf("decoded %dx%d, reported %dx%d", bd.Dx(), bd.Dy(), w, h)
	}
	if w != mons[0].W || h != mons[0].H {
		t.Fatalf("capture %dx%d, monitor0 %dx%d", w, h, mons[0].W, mons[0].H)
	}
	// Level 3 through the shared wrapper: never above native size, never
	// above the 4 MiB hard cap.
	got, ww, hh, err := sizeLimited{b}.Capture(context.Background(), 0, 3)
	if err != nil {
		t.Fatalf("level 3 wrapper: %v", err)
	}
	if len(got) > proto.ScreenHardMaxBytes {
		t.Fatalf("level 3 over hard cap: %d bytes", len(got))
	}
	if ww > mons[0].W || hh > mons[0].H {
		t.Fatalf("level 3 %dx%d above native %dx%d", ww, hh, mons[0].W, mons[0].H)
	}
}
