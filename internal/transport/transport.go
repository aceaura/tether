// Package transport defines the pluggable message transport abstraction.
package transport

import (
	"context"
	"encoding/json"
	"errors"
)

type Kind string

const (
	KindCmd  Kind = "cmd"
	KindRes  Kind = "res"
	KindHB   Kind = "hb"
	KindCtrl Kind = "ctrl"

	KindInput     Kind = "input"
	KindScreen    Kind = "screen"
	KindInputRes  Kind = "input_result"
	KindScreenRes Kind = "screen_result"
)

// Envelope is the minimal unit inside the encryption boundary; Kind decides
// how Body deserializes (proto.Command / Result / Heartbeat / Ctrl).
type Envelope struct {
	Kind Kind            `json:"k"`
	Body json.RawMessage `json:"b"`
}

// Transport hides chunking, encryption and reconnection behind a reliable,
// ordered, bidirectional pipe of Envelopes.
type Transport interface {
	Send(ctx context.Context, e Envelope) error
	Recv(ctx context.Context) (Envelope, error)
	SessionID() string
	Close() error
}

// ErrClosed means the transport is permanently closed (session ended, no resume).
var ErrClosed = errors.New("transport closed")

// ErrReconnecting means sending is temporarily unavailable; callers should wait.
var ErrReconnecting = errors.New("transport reconnecting")
