package screencap

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/proto"
)

type fakeBackend struct {
	png  []byte
	w, h int
	err  error
}

func (f fakeBackend) Probe() (hid.Support, []Monitor) {
	return hid.Support{Supported: true, Backend: "fake"}, []Monitor{{Index: 0, W: f.w, H: f.h, Primary: true}}
}

func (f fakeBackend) Capture(context.Context, int, int) ([]byte, int, int, error) {
	return f.png, f.w, f.h, f.err
}

func solidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(1))
	rng.Read(img.Pix)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSizeCapKeepsSmallImage(t *testing.T) {
	raw := solidPNG(t, 8, 8)
	b := sizeLimited{fakeBackend{png: raw, w: 8, h: 8}}
	got, w, h, err := b.Capture(context.Background(), 0, 0)
	if err != nil {
		t.Fatalf("small image must pass: %v", err)
	}
	if !bytes.Equal(got, raw) || w != 8 || h != 8 {
		t.Fatalf("small image must be untouched: %d bytes %dx%d", len(got), w, h)
	}
}

func TestSizeCapDownscalesToFit(t *testing.T) {
	raw := noisePNG(t, 1024, 1024)
	if len(raw) <= proto.MaxScreenBytes {
		t.Fatalf("fixture must exceed budget: %d bytes", len(raw))
	}
	b := sizeLimited{fakeBackend{png: raw, w: 1024, h: 1024}}
	got, w, h, err := b.Capture(context.Background(), 0, 0)
	if err != nil {
		t.Fatalf("downscale: %v", err)
	}
	if len(got) > proto.MaxScreenBytes {
		t.Fatalf("still over budget: %d bytes", len(got))
	}
	img, err := png.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatalf("downscaled PNG must decode: %v", err)
	}
	bd := img.Bounds()
	if w >= 1024 || h >= 1024 {
		t.Fatalf("dimensions must shrink: %dx%d", w, h)
	}
	if bd.Dx() != w || bd.Dy() != h {
		t.Fatalf("reported %dx%d, decoded %dx%d", w, h, bd.Dx(), bd.Dy())
	}
}

func TestLongEdgeCapPreservesAspect(t *testing.T) {
	raw := solidPNG(t, 2560, 1440)
	if len(raw) > proto.MaxScreenBytes {
		t.Fatalf("solid fixture must fit the byte budget: %d bytes", len(raw))
	}
	b := sizeLimited{fakeBackend{png: raw, w: 2560, h: 1440}}
	got, w, h, err := b.Capture(context.Background(), 0, 0)
	if err != nil {
		t.Fatalf("long-edge cap: %v", err)
	}
	if w != proto.MaxScreenLongEdge || h != 882 {
		t.Fatalf("want 1568x882, got %dx%d", w, h)
	}
	img, err := png.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatalf("capped PNG must decode: %v", err)
	}
	if bd := img.Bounds(); bd.Dx() != w || bd.Dy() != h {
		t.Fatalf("reported %dx%d, decoded %dx%d", w, h, bd.Dx(), bd.Dy())
	}
}

func TestSizeCapPassesErrors(t *testing.T) {
	want := errors.New("boom")
	b := sizeLimited{fakeBackend{err: want}}
	if _, _, _, err := b.Capture(context.Background(), 0, 0); !errors.Is(err, want) {
		t.Fatalf("backend error must pass through, got %v", err)
	}
}

func TestLadderSmallImageAllLevels(t *testing.T) {
	raw := solidPNG(t, 8, 8)
	b := sizeLimited{fakeBackend{png: raw, w: 8, h: 8}}
	for lvl := 0; lvl <= proto.MaxScreenLevel; lvl++ {
		got, w, h, err := b.Capture(context.Background(), 0, lvl)
		if err != nil {
			t.Fatalf("level %d: %v", lvl, err)
		}
		if !bytes.Equal(got, raw) || w != 8 || h != 8 {
			t.Fatalf("level %d must keep small image byte-identical: %d bytes %dx%d", lvl, len(got), w, h)
		}
	}
}

func TestLadderNoiseMonotonic(t *testing.T) {
	raw := noisePNG(t, 1280, 1280)
	b := sizeLimited{fakeBackend{png: raw, w: 1280, h: 1280}}
	prevPixels, prevBytes := 0, 0
	for lvl := 0; lvl <= proto.MaxScreenLevel; lvl++ {
		edge, budget, _ := proto.ScreenPreset(lvl)
		got, w, h, err := b.Capture(context.Background(), 0, lvl)
		if err != nil {
			t.Fatalf("level %d: %v", lvl, err)
		}
		if len(got) > budget {
			t.Fatalf("level %d over budget: %d > %d", lvl, len(got), budget)
		}
		if edge > 0 && (w > edge || h > edge) {
			t.Fatalf("level %d over long edge: %dx%d > %d", lvl, w, h, edge)
		}
		img, err := png.Decode(bytes.NewReader(got))
		if err != nil {
			t.Fatalf("level %d decode: %v", lvl, err)
		}
		if bd := img.Bounds(); bd.Dx() != w || bd.Dy() != h {
			t.Fatalf("level %d reported %dx%d, decoded %dx%d", lvl, w, h, bd.Dx(), bd.Dy())
		}
		if w*h < prevPixels || len(got) < prevBytes {
			t.Fatalf("level %d quality regressed: pixels %d->%d bytes %d->%d", lvl, prevPixels, w*h, prevBytes, len(got))
		}
		prevPixels, prevBytes = w*h, len(got)
	}
	if prevPixels >= 1280*1280 {
		t.Fatal("level 0 must have downscaled the oversized noise fixture")
	}
}

func TestLadderLevel3NativePassthrough(t *testing.T) {
	raw := noisePNG(t, 900, 900)
	if len(raw) > proto.ScreenHardMaxBytes {
		t.Fatalf("fixture must fit the hard cap: %d bytes", len(raw))
	}
	b := sizeLimited{fakeBackend{png: raw, w: 900, h: 900}}
	got, w, h, err := b.Capture(context.Background(), 0, 3)
	if err != nil {
		t.Fatalf("level 3: %v", err)
	}
	if !bytes.Equal(got, raw) || w != 900 || h != 900 {
		t.Fatalf("level 3 must ship the native image untouched: %d bytes %dx%d", len(got), w, h)
	}
	got0, _, _, err := b.Capture(context.Background(), 0, 0)
	if err != nil {
		t.Fatalf("level 0: %v", err)
	}
	if len(got0) >= len(raw) {
		t.Fatal("level 0 must downscale what level 3 ships natively")
	}
}

func TestInvalidLevelRejected(t *testing.T) {
	b := sizeLimited{fakeBackend{png: solidPNG(t, 8, 8), w: 8, h: 8}}
	for _, lvl := range []int{-1, proto.MaxScreenLevel + 1} {
		_, _, _, err := b.Capture(context.Background(), 0, lvl)
		if err == nil || !strings.Contains(err.Error(), "invalid_level") {
			t.Fatalf("level %d: want invalid_level, got %v", lvl, err)
		}
	}
}
