package proto

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MaxScreenBytes is the byte budget of the recommended screen preset: raw
// PNGs above this are downscaled losslessly by screencap.Default before
// leaving the agent, so terminal/UI text stays crisp for AI reading.
// 256 KiB raw ≈ 341 KiB base64, far inside the wire budget
// (MaxChunksPerMsg*ChunkBytes = 8 MiB ciphertext).
const MaxScreenBytes = 256 << 10

// MaxScreenLongEdge is the primary preset knob, matching vision-model tile
// economics: Anthropic downsamples images whose long edge exceeds ~1568px
// anyway, so shipping more pixels wastes bandwidth and tokens. Aspect ratio
// is preserved; the byte budget above applies after this cap.
const MaxScreenLongEdge = 1568

type Screen struct {
	ID      string `json:"id"`
	TS      int64  `json:"ts"`
	Client  string `json:"client,omitempty"`
	Monitor int    `json:"monitor"`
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
	Rejected   string `json:"rejected,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Sig        string `json:"sig"`
}

func screenPayload(c Screen) string {
	return strings.Join([]string{c.ID, strconv.FormatInt(c.TS, 10), c.Client, strconv.Itoa(c.Monitor), strconv.Itoa(c.Timeout)}, "|")
}

func screenResultPayload(r ScreenResult) string {
	return strings.Join([]string{r.ID, strconv.FormatInt(r.TS, 10), strconv.Itoa(r.ExitCode), r.PNG, r.SHA256, strconv.Itoa(r.Width), strconv.Itoa(r.Height), strconv.Itoa(r.Monitor), r.Rejected, strconv.FormatInt(r.DurationMs, 10)}, "|")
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
