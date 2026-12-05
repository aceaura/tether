// Package thumb writes downscaled JPEG thumbnails of screen captures so the
// agent and controller logs can show what was captured without carrying image
// bytes through the audit stream.
package thumb

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sort"

	xdraw "golang.org/x/image/draw"
)

const (
	// MaxLongEdge is the thumbnail long-edge cap in pixels.
	MaxLongEdge = 320
	// Quality is the JPEG quality of a thumbnail.
	Quality = 72
	// Keep is how many thumbnails a directory retains; older ones are pruned
	// on write so the log never grows an unbounded image cache.
	Keep = 64
)

// Save decodes a PNG, downscales it to MaxLongEdge and writes dir/name.jpg
// with 0600, returning the path. Callers treat errors as non-fatal: a missing
// thumbnail only costs the log entry its picture.
func Save(pngBytes []byte, dir, name string) (string, error) {
	src, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return "", err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long := w
	if h > long {
		long = h
	}
	tw, th := w, h
	if long > MaxLongEdge {
		scale := float64(MaxLongEdge) / float64(long)
		tw = int(float64(w)*scale + 0.5)
		th = int(float64(h)*scale + 0.5)
	}
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)

	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: Quality}); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name+".jpg")
	tmp, err := os.CreateTemp(dir, ".thumb-*.tmp")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	_ = os.Chmod(tmp.Name(), 0600)
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	prune(dir)
	return path, nil
}

// prune drops the oldest thumbnails beyond Keep. Best effort by design.
func prune(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		path string
		mod  int64
	}
	items := make([]item, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || filepath.Ext(e.Name()) != ".jpg" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, item{path: filepath.Join(dir, e.Name()), mod: info.ModTime().UnixNano()})
	}
	if len(items) <= Keep {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod < items[j].mod })
	for _, it := range items[:len(items)-Keep] {
		_ = os.Remove(it.path)
	}
}
