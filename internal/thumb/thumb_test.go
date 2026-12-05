package thumb

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func samplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode sample: %v", err)
	}
	return buf.Bytes()
}

func TestSaveDownscalesAndWrites(t *testing.T) {
	dir := t.TempDir()
	path, err := Save(samplePNG(t, 1280, 720), dir, "abc123")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if filepath.Dir(path) != dir || filepath.Base(path) != "abc123.jpg" {
		t.Fatalf("unexpected path %q", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("thumbnail is not a JPEG: %v", err)
	}
	b := img.Bounds()
	if b.Dx() != MaxLongEdge || b.Dy() != 180 {
		t.Fatalf("thumbnail is %dx%d, want %dx180 (aspect preserved)", b.Dx(), b.Dy(), MaxLongEdge)
	}
	if len(raw) >= 1280*720 {
		t.Fatal("thumbnail is not smaller than the source")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(ents) != 1 {
		t.Fatalf("dir has %d entries, want only the thumbnail (temp file leaked)", len(ents))
	}
}

func TestSaveKeepsSmallImagesAndRejectsGarbage(t *testing.T) {
	dir := t.TempDir()
	path, err := Save(samplePNG(t, 100, 50), dir, "small")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Fatalf("small image was resized to %dx%d", b.Dx(), b.Dy())
	}
	if _, err := Save([]byte("not a png"), dir, "bad"); err == nil {
		t.Fatal("garbage accepted")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("garbage write left %d entries, want only the good thumbnail", len(ents))
	}
}

func TestSavePrunesOldThumbnails(t *testing.T) {
	dir := t.TempDir()
	src := samplePNG(t, 64, 64)
	for i := 0; i < Keep+10; i++ {
		if _, err := Save(src, dir, "t"+string(rune('a'+i%26))+string(rune('a'+i/26))); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(ents) != Keep {
		t.Fatalf("kept %d thumbnails, want %d", len(ents), Keep)
	}
}
