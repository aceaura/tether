package proto

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxInputEvents caps one input batch (requirement 2.3).
	MaxInputEvents = 256
	// MaxInputTextRunes caps the total rune count of text events in one batch.
	MaxInputTextRunes = 4096
	// DefaultOpTimeout is the op timeout when unspecified, in seconds.
	DefaultOpTimeout = 30
	// MaxOpTimeout is the upper bound of a single input/screen op timeout.
	MaxOpTimeout = 60
	// MaxPurposeRunes caps the human-readable purpose attached to a batch.
	MaxPurposeRunes = 200
)

// InputEvent is one atomic key/mouse event. Expansion of composite tokens
// (key combos, click, dblclick) happens in internal/inputspec before signing.
type InputEvent struct {
	Type   string   `json:"type"` // key|text|mouse_move|mouse_button|wheel
	Mods   []string `json:"mods,omitempty"`
	Key    string   `json:"key,omitempty"`
	Text   string   `json:"text,omitempty"`
	X      int      `json:"x,omitempty"`
	Y      int      `json:"y,omitempty"`
	Button string   `json:"button,omitempty"` // left|right|middle
	Action string   `json:"action,omitempty"` // down|up
	DY     int      `json:"dy,omitempty"`
	DX     int      `json:"dx,omitempty"`
}

type Input struct {
	ID      string       `json:"id"`
	TS      int64        `json:"ts"`
	Client  string       `json:"client,omitempty"`
	Events  []InputEvent `json:"events"`
	Purpose string       `json:"purpose,omitempty"` // 这次键鼠操控要做什么（人类可读，非指令本身）
	Timeout int          `json:"timeout_sec"`
	Sig     string       `json:"sig"`
}

// ClampPurpose normalizes a purpose for signing and audit: control characters
// become spaces (audit lines are newline-delimited) and the text is cut to
// MaxPurposeRunes. Both ends apply it, so sign and verify always agree.
func ClampPurpose(s string) string {
	clean := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	r := []rune(strings.TrimSpace(clean))
	if len(r) > MaxPurposeRunes {
		r = r[:MaxPurposeRunes]
	}
	return string(r)
}

type InputResult struct {
	ID         string `json:"id"`
	TS         int64  `json:"ts"`
	ExitCode   int    `json:"exit_code"`
	Injected   int    `json:"injected"`
	Rejected   string `json:"rejected,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Sig        string `json:"sig"`
}

func inputPayload(c Input) string {
	ev, _ := json.Marshal(c.Events)
	parts := []string{c.ID, strconv.FormatInt(c.TS, 10), c.Client, string(ev), strconv.Itoa(c.Timeout)}
	// An empty purpose keeps the payload byte-identical to pre-purpose
	// versions so mixed old/new deployments still verify; a non-empty one is
	// appended and therefore covered by the signature.
	if p := ClampPurpose(c.Purpose); p != "" {
		parts = append(parts, p)
	}
	return strings.Join(parts, "|")
}

func inputResultPayload(r InputResult) string {
	return strings.Join([]string{r.ID, strconv.FormatInt(r.TS, 10), strconv.Itoa(r.ExitCode), strconv.Itoa(r.Injected), r.Rejected, strconv.FormatInt(r.DurationMs, 10)}, "|")
}

func SignInput(secret string, c *Input) { c.Sig = Sign(secret, inputPayload(*c)) }

func VerifyInput(secret string, c Input) error {
	if !checkSig(secret, inputPayload(c), c.Sig) {
		return fmt.Errorf("bad signature")
	}
	if skew := time.Since(time.Unix(c.TS, 0)); skew > MaxClockSkew || skew < -MaxClockSkew {
		return fmt.Errorf("stale timestamp (%s off)", skew.Round(time.Second))
	}
	return nil
}

func SignInputResult(secret string, r *InputResult) { r.Sig = Sign(secret, inputResultPayload(*r)) }

func VerifyInputResult(secret string, r InputResult) bool {
	return checkSig(secret, inputResultPayload(r), r.Sig)
}
