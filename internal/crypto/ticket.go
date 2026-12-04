package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// NewTicket generates TicketBytes random bytes in base64url form. Tickets can
// only rebind a connection, never rebuild the crypto session (design.md §4.4).
func NewTicket() (string, error) {
	b := make([]byte, TicketBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("crypto: generate ticket: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// TicketHash returns hex(SHA256("tether-ticket-v1|" + t)); the relay stores
// only the hash.
func TicketHash(t string) string {
	sum := sha256.Sum256([]byte("tether-ticket-v1|" + t))
	return hex.EncodeToString(sum[:])
}
