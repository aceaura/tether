// Package screencap captures one PNG per monitor and downscales it losslessly
// to fit the requested quality level's budget (proto.ScreenPreset). Backends
// are cgo-free: Windows GDI syscalls, macOS screencapture(1), Linux
// scrot/import candidates.
package screencap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"

	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/proto"
	"golang.org/x/image/draw"
)

// Monitor is one display in DPI-aware absolute pixels (virtual screen).
type Monitor struct {
	Index   int  `json:"index"`
	X       int  `json:"x"`
	Y       int  `json:"y"`
	W       int  `json:"w"`
	H       int  `json:"h"`
	Primary bool `json:"primary"`
}

// Backend probes displays and captures PNG bytes (full resolution; the
// Default wrapper applies the quality-level preset).
type Backend interface {
	Probe() (hid.Support, []Monitor)
	Capture(ctx context.Context, monitor, level int) (png []byte, w, h int, err error)
}

var (
	// ErrScreenTooLarge means the image cannot fit the requested level's
	// byte budget even after downscaling to a sub-pixel dimension.
	ErrScreenTooLarge = errors.New("screen_too_large")
	// ErrUnknownMonitor means the requested monitor index does not exist.
	ErrUnknownMonitor = errors.New("unknown_monitor")
)

// Quality presets (proto.ScreenPreset), applied platform-independently by
// the Default wrapper:
//  1. long edge capped at the level's limit (aspect preserved; level 3 has
//     no cap and ships the native image);
//  2. if the PNG still exceeds the level's byte budget, shrink by
//     downscaleStep per pass until it fits.
//
// Lossless PNG (rather than lossy JPEG) keeps terminal/UI text crisp for AI
// reading; resolution reduction, not quantization, is the size knob.
const downscaleStep = 0.75

// Default returns the platform backend wrapped with the shared size preset.
func Default() Backend { return sizeLimited{platformDefault()} }

type sizeLimited struct{ inner Backend }

func (s sizeLimited) Probe() (hid.Support, []Monitor) { return s.inner.Probe() }

func (s sizeLimited) Capture(ctx context.Context, monitor, level int) ([]byte, int, int, error) {
	longEdge, budget, ok := proto.ScreenPreset(level)
	if !ok {
		return nil, 0, 0, fmt.Errorf("invalid_level: %d", level)
	}
	raw, _, _, err := s.inner.Capture(ctx, monitor, level)
	if err != nil {
		return nil, 0, 0, err
	}
	// The returned dimensions always describe the returned bytes, so read
	// them from the PNG header rather than trusting the backend report.
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: png decode: %w", err)
	}
	w, h := cfg.Width, cfg.Height
	if (longEdge == 0 || (w <= longEdge && h <= longEdge)) && len(raw) <= budget {
		return raw, w, h, nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: png decode: %w", err)
	}
	src := img.Bounds()
	if longEdge > 0 && (src.Dx() > longEdge || src.Dy() > longEdge) {
		long := src.Dx()
		if src.Dy() > long {
			long = src.Dy()
		}
		f := float64(longEdge) / float64(long)
		nw, nh := int(float64(src.Dx())*f), int(float64(src.Dy())*f)
		if nw < 1 {
			nw = 1
		}
		if nh < 1 {
			nh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, src, draw.Src, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err != nil {
			return nil, 0, 0, fmt.Errorf("screen_unavailable: png encode: %w", err)
		}
		raw, img, src = buf.Bytes(), dst, dst.Bounds()
		w, h = nw, nh
	}
	for len(raw) > budget {
		nw := int(float64(src.Dx()) * downscaleStep)
		nh := int(float64(src.Dy()) * downscaleStep)
		if nw < 1 || nh < 1 {
			return nil, 0, 0, ErrScreenTooLarge
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, src, draw.Src, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err != nil {
			return nil, 0, 0, fmt.Errorf("screen_unavailable: png encode: %w", err)
		}
		raw, img, src = buf.Bytes(), dst, dst.Bounds()
		w, h = nw, nh
	}
	return raw, w, h, nil
}
