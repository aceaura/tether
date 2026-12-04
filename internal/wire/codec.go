package wire

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/transport"
)

// Outbound order is fixed (design.md §3.4):
// inner message HMAC-signed → Envelope → JSON → AEAD seal → split ciphertext
// → base64 → frames. The HMAC signature is produced by the caller inside
// Envelope.Body; this codec only handles the Envelope layer. Inbound is the
// strict reverse. Splitting before encryption (one AEAD per chunk) would
// deviate from the design.

// Marshal runs the full outbound path: JSON → Session.Seal → Split.
func Marshal(s *crypto.Session, sid string, e transport.Envelope) ([]Frame, error) {
	plain, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("wire: marshal envelope: %w", err)
	}
	ct, err := s.Seal(plain)
	if err != nil {
		return nil, fmt.Errorf("wire: seal: %w", err)
	}
	msgID, err := newMsgID()
	if err != nil {
		return nil, err
	}
	return Split(sid, msgID, ct)
}

// Unmarshal runs the full inbound path: Session.Open → JSON.
func Unmarshal(s *crypto.Session, ciphertext []byte) (transport.Envelope, error) {
	plain, err := s.Open(ciphertext)
	if err != nil {
		return transport.Envelope{}, fmt.Errorf("wire: open: %w", err)
	}
	var e transport.Envelope
	if err := json.Unmarshal(plain, &e); err != nil {
		return transport.Envelope{}, fmt.Errorf("wire: unmarshal envelope: %w", err)
	}
	return e, nil
}

// ChunkBody decodes a data frame's base64 body back into ciphertext bytes.
func ChunkBody(f Frame) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(f.Body)
	if err != nil {
		return nil, fmt.Errorf("wire: chunk body: %w", err)
	}
	return b, nil
}

func newMsgID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("wire: message id: %w", err)
	}
	return hex.EncodeToString(b), nil
}
