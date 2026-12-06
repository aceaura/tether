// Package wire implements the tether line protocol: frames, chunking,
// reassembly, dedupe, keepalive and the Envelope codec (design.md §3).
package wire

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

// Constants from the contract table in requirements.md.
const (
	// Size derivation (design.md §3.3): API Gateway caps a WebSocket frame at
	// 32 KB and a message at 128 KB. A 90000-byte ciphertext chunk base64s to
	// 120000 B; +256 B envelope overhead = 120256 B < 131072 B message budget.
	// Frames above WSFrameBytes are split into continuation frames by the
	// sender (wss.writeMessage) so the relay reassembles one ≤128 KB message.
	MaxFrameBytes       = 131072
	WSFrameBytes        = 32768
	ChunkBytes          = 90000
	FrameOverheadBudget = 256
	ReassembleTimeout   = 30 * time.Second
	MaxChunksPerMsg     = 512
	PingInterval        = 4 * time.Minute
	PongTimeout         = 30 * time.Second
	DedupeWindow        = 15 * time.Minute
	ProtocolVersion     = 3 // 3: 90KB chunks + continuation frames (§3.3); no backward compat, relay rejects v<=2 with bad_version
)

// Type is the frame type (design.md §3.1).
type Type string

const (
	TypeHello   Type = "hello"    // agent → relay: register pairing slot
	TypeHelloOK Type = "hello_ok" // relay → agent: slot created, with expiry
	TypePair    Type = "pair"     // client → relay: request matching via pair_hash
	TypePaired  Type = "paired"   // relay → both: sid, ticket; client also gets Noise msg1 (pek)
	TypeResume  Type = "resume"   // either → relay: rebind connection with ticket
	TypeResumed Type = "resumed"  // relay → that side: new ticket, then OUTBOX drain
	TypeData    Type = "data"     // both: ciphertext chunk
	TypePing    Type = "ping"     // both: keepalive
	TypePong    Type = "pong"     // both: keepalive reply
	TypeBye     Type = "bye"      // both: end session, with reason
	TypeErr     Type = "err"      // relay → one side: with error code
	TypeHS      Type = "hs"       // both: Noise handshake message (v1 task 13, §4.5)
)

// Noise handshake message numbers (design.md §4.5): hs.Seq ∈ HSMsg1..HSMsg3.
const (
	HSMsg1 = 1 // agent → client: XX msg1 (e); stashed in the pair slot while pending
	HSMsg2 = 2 // client → agent: XX msg2 (e, ee, s, es)
	HSMsg3 = 3 // agent → client: XX msg3 (s, se) with the pair-code PSK mixed in
)

// ReasonHandshakeFailed is the bye reason sent when a Noise Read fails
// (wrong pair code surfaces at the msg3 PSK check, design.md §4.5).
const ReasonHandshakeFailed = "handshake_failed"

// Error codes shared by relay and both ends (design.md §3.1).
const (
	CodeBadVersion       = "bad_version"
	CodePairCollision    = "pair_collision"
	CodePairNotFound     = "pair_not_found"
	CodePairLocked       = "pair_locked"
	CodeRateLimited      = "rate_limited"
	CodeUnauthenticated  = "unauthenticated"
	CodeSessionNotFound  = "session_not_found"
	CodeBadTicket        = "bad_ticket"
	CodePeerGone         = "peer_gone"
	CodeFrameTooLarge    = "frame_too_large"
	CodeReassemblyFailed = "reassembly_failed"
	CodeInternal         = "internal"
)

// Frame is one WebSocket text message; json tags are fixed by design.md §3.1.
type Frame struct {
	T     Type   `json:"t"`
	V     int    `json:"v,omitempty"` // ProtocolVersion, only on hello/pair/resume
	Sid   string `json:"sid,omitempty"`
	MsgID string `json:"mid,omitempty"`
	Seq   int    `json:"seq,omitempty"`
	Last  bool   `json:"last,omitempty"`
	Body  string `json:"b,omitempty"` // base64(ciphertext chunk)

	PairHash string `json:"ph,omitempty"`
	PubKey   string `json:"pk,omitempty"`  // optional since v2 (MVP X25519 legacy; relays ignore it)
	PeerKey  string `json:"pek,omitempty"` // v2: paired→client carries base64(Noise msg1); agent gets none
	Ticket   string `json:"tk,omitempty"`
	Role     string `json:"role,omitempty"` // "agent" | "client"
	TTLSec   int64  `json:"ttl,omitempty"`
	PTTLSec  int64  `json:"pttl,omitempty"` // agent-requested pair-code validity; relays clamp it and fall back to their default when absent
	Long     bool   `json:"long,omitempty"` // long-lived session: relay renews by activity instead of a fixed expiry; absent/false = short-lived
	Code     string `json:"code,omitempty"` // machine-readable err code
	Msg      string `json:"msg,omitempty"`  // human-readable err/bye note
	ExpireAt int64  `json:"exp,omitempty"`
}

// Validate checks required fields per T and Body size legality.
func (f Frame) Validate() error {
	switch f.T {
	case TypeHello:
		if f.V != ProtocolVersion {
			return fmt.Errorf("wire: hello: bad version %d", f.V)
		}
		if f.PairHash == "" {
			return fmt.Errorf("wire: hello: missing ph")
		}
	case TypeHelloOK:
		// exp is advisory; sid is carried since v2 (Noise prologue input).
	case TypePair:
		if f.V != ProtocolVersion {
			return fmt.Errorf("wire: pair: bad version %d", f.V)
		}
		if f.PairHash == "" {
			return fmt.Errorf("wire: pair: missing ph")
		}
	case TypePaired:
		// pek is optional: only the client side receives Noise msg1 (§4.5).
		if f.Sid == "" || f.Ticket == "" || f.Role == "" {
			return fmt.Errorf("wire: paired: missing sid/tk/role")
		}
	case TypeHS:
		if f.Sid == "" {
			return fmt.Errorf("wire: hs: missing sid")
		}
		if f.Seq < HSMsg1 || f.Seq > HSMsg3 {
			return fmt.Errorf("wire: hs: seq %d out of range %d..%d", f.Seq, HSMsg1, HSMsg3)
		}
		if f.Body == "" {
			return fmt.Errorf("wire: hs: empty body")
		}
		if _, err := base64.StdEncoding.DecodeString(f.Body); err != nil {
			return fmt.Errorf("wire: hs: body not base64: %w", err)
		}
	case TypeResume:
		if f.V != ProtocolVersion {
			return fmt.Errorf("wire: resume: bad version %d", f.V)
		}
		if f.Sid == "" || f.Ticket == "" {
			return fmt.Errorf("wire: resume: missing sid or tk")
		}
	case TypeResumed:
		if f.Sid == "" || f.Ticket == "" {
			return fmt.Errorf("wire: resumed: missing sid or tk")
		}
	case TypeData:
		if f.Sid == "" || f.MsgID == "" {
			return fmt.Errorf("wire: data: missing sid or mid")
		}
		if f.Seq < 0 || f.Seq >= MaxChunksPerMsg {
			return fmt.Errorf("wire: data: seq %d out of range", f.Seq)
		}
		if f.Body == "" {
			return fmt.Errorf("wire: data: empty body")
		}
		raw, err := base64.StdEncoding.DecodeString(f.Body)
		if err != nil {
			return fmt.Errorf("wire: data: body not base64: %w", err)
		}
		if len(raw) > ChunkBytes {
			return fmt.Errorf("wire: data: chunk %d exceeds ChunkBytes %d", len(raw), ChunkBytes)
		}
	case TypePing, TypePong, TypeBye:
		// no required fields
	case TypeErr:
		if f.Code == "" {
			return fmt.Errorf("wire: err: missing code")
		}
	default:
		return fmt.Errorf("wire: unknown frame type %q", f.T)
	}
	return nil
}

// Encode serializes the frame into one WebSocket text message and asserts it
// does not exceed MaxFrameBytes.
func Encode(f Frame) ([]byte, error) {
	b, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("wire: encode: %w", err)
	}
	if len(b) > MaxFrameBytes {
		return nil, fmt.Errorf("wire: encoded frame %d bytes exceeds MaxFrameBytes %d", len(b), MaxFrameBytes)
	}
	return b, nil
}

// Decode deserializes and validates a frame.
func Decode(b []byte) (Frame, error) {
	if len(b) > MaxFrameBytes {
		return Frame{}, fmt.Errorf("wire: frame %d bytes exceeds MaxFrameBytes %d", len(b), MaxFrameBytes)
	}
	var f Frame
	if err := json.Unmarshal(b, &f); err != nil {
		return Frame{}, fmt.Errorf("wire: decode: %w", err)
	}
	if err := f.Validate(); err != nil {
		return Frame{}, err
	}
	return f, nil
}

// IsControl reports whether t is a non-data control frame; the read loop
// routes on this.
func IsControl(t Type) bool {
	return t != TypeData
}
