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
	Timeout int          `json:"timeout_sec"`
	Sig     string       `json:"sig"`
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
	return strings.Join([]string{c.ID, strconv.FormatInt(c.TS, 10), c.Client, string(ev), strconv.Itoa(c.Timeout)}, "|")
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
