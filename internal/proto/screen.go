package proto

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MaxScreenBytes is the byte budget of the level-0 (default) screen preset:
// raw PNGs above this are downscaled losslessly by screencap.Default before
// leaving the agent, so terminal/UI text stays crisp for AI reading.
// 256 KiB raw ≈ 341 KiB base64, far inside the wire budget
// (MaxChunksPerMsg*ChunkBytes = 8 MiB ciphertext). Higher --level presets
// raise this budget up to ScreenHardMaxBytes.
const MaxScreenBytes = 256 << 10

// MaxScreenLongEdge is the primary preset knob, matching vision-model tile
// economics: Anthropic downsamples images whose long edge exceeds ~1568px
// anyway, so shipping more pixels wastes bandwidth and tokens. Aspect ratio
// is preserved; the byte budget above applies after this cap.
const MaxScreenLongEdge = 1568

// ScreenHardMaxBytes is the absolute ceiling for any quality level: even a
// level-3 native-resolution capture must fit after downscaling.
const ScreenHardMaxBytes = 4 << 20

// MaxScreenLevel is the top of the explicit quality ladder (screen --level).
const MaxScreenLevel = 3

// screenPresets is the quality ladder: long edge cap (0 = native, no cap)
// and PNG byte budget per level. Both knobs are non-decreasing so each
// re-request at a higher level yields equal or better detail.
var screenPresets = [MaxScreenLevel + 1]struct{ longEdge, budget int }{
	{MaxScreenLongEdge, MaxScreenBytes},
	{2048, 1 << 20},
	{3136, 2 << 20},
	{0, ScreenHardMaxBytes},
}

// ScreenPreset returns the preset for a quality level; ok is false when the
// level is outside 0..MaxScreenLevel.
func ScreenPreset(level int) (longEdge, budget int, ok bool) {
	if level < 0 || level > MaxScreenLevel {
		return 0, 0, false
	}
	p := screenPresets[level]
	return p.longEdge, p.budget, true
}

type Screen struct {
	ID      string `json:"id"`
	TS      int64  `json:"ts"`
	Client  string `json:"client,omitempty"`
	Monitor int    `json:"monitor"`
	Level   int    `json:"level,omitempty"`
	Timeout int    `json:"timeout_sec"`
	Sig     string `json:"sig"`
}

type ScreenResult struct {
	ID         string `json:"id"`
	TS         int64  `json:"ts"`
	ExitCode   int    `json:"exit_code"`
	PNG        string `json:"png"`    // base64(std) of the raw PNG
	SHA256     string `json:"sha256"` // hex of the raw PNG bytes
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Monitor    int    `json:"monitor"`
	Level      int    `json:"level,omitempty"`
	Rejected   string `json:"rejected,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Sig        string `json:"sig"`
}

// Level 0 keeps the payload byte-identical to pre-ladder versions so mixed
// old/new deployments still verify default captures; a non-zero level is
// appended and thus covered by the signature (downgrading it breaks verify).
func screenPayload(c Screen) string {
	parts := []string{c.ID, strconv.FormatInt(c.TS, 10), c.Client, strconv.Itoa(c.Monitor), strconv.Itoa(c.Timeout)}
	if c.Level != 0 {
		parts = append(parts, strconv.Itoa(c.Level))
	}
	return strings.Join(parts, "|")
}

func screenResultPayload(r ScreenResult) string {
	parts := []string{r.ID, strconv.FormatInt(r.TS, 10), strconv.Itoa(r.ExitCode), r.PNG, r.SHA256, strconv.Itoa(r.Width), strconv.Itoa(r.Height), strconv.Itoa(r.Monitor), r.Rejected, strconv.FormatInt(r.DurationMs, 10)}
	if r.Level != 0 {
		parts = append(parts, strconv.Itoa(r.Level))
	}
	return strings.Join(parts, "|")
}

func SignScreen(secret string, c *Screen) { c.Sig = Sign(secret, screenPayload(*c)) }

func VerifyScreen(secret string, c Screen) error {
	if !checkSig(secret, screenPayload(c), c.Sig) {
		return fmt.Errorf("bad signature")
	}
	if skew := time.Since(time.Unix(c.TS, 0)); skew > MaxClockSkew || skew < -MaxClockSkew {
		return fmt.Errorf("stale timestamp (%s off)", skew.Round(time.Second))
	}
	return nil
}

func SignScreenResult(secret string, r *ScreenResult) { r.Sig = Sign(secret, screenResultPayload(*r)) }

func VerifyScreenResult(secret string, r ScreenResult) bool {
	return checkSig(secret, screenResultPayload(r), r.Sig)
}
