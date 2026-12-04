// Package hid injects ordered key/mouse event batches. Backends are cgo-free:
// Windows SendInput syscalls, macOS JXA/CoreGraphics, Linux xdotool.
package hid

import (
	"context"
	"errors"

	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
)

// Support describes backend availability; Reason is machine-readable when
// Supported is false (no_backend:<goos>, wayland_unsupported, ...).
type Support struct {
	Supported bool   `json:"supported"`
	Backend   string `json:"backend"`
	Reason    string `json:"reason,omitempty"`
}

// Backend probes availability and injects a validated atomic event batch.
// Inject returns the number of injected units; on mid-batch failure it returns
// the count injected so far plus an error (no retry, requirement 2.7).
type Backend interface {
	Probe() Support
	Inject(ctx context.Context, ev []proto.InputEvent, vr inputspec.Rect) (injected int, err error)
}

// ErrBlocked means the OS refused injection (UIPI / secure desktop): SendInput
// inserted zero events (requirement 2.6).
var ErrBlocked = errors.New("input blocked (UIPI/secure desktop)")
