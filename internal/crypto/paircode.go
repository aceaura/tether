// Package crypto implements pairing codes, the X25519+PSK handshake and the
// ChaCha20-Poly1305 session encryption for tether (design.md §4).
package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// Alphabet is Crockford base32 without I, L, O, U (design.md §4.1).
const Alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// Constants from the contract table in requirements.md.
const (
	PairCodeLen     = 8
	PairCodeTTL     = 5 * time.Minute
	SessionKeyBytes = 32
	TicketBytes     = 32
)

// NewPairCode generates a PairCodeLen-character code with crypto/rand
// (5 bits per character × 8 = 40 bits of entropy).
func NewPairCode() (string, error) {
	var b strings.Builder
	max := big.NewInt(int64(len(Alphabet)))
	for i := 0; i < PairCodeLen; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("crypto: generate pair code: %w", err)
		}
		b.WriteByte(Alphabet[n.Int64()])
	}
	return b.String(), nil
}

// FormatPairCode inserts a hyphen as ABCD-EFGH, for display and dictation only.
// Inputs that are not PairCodeLen long are returned unchanged.
func FormatPairCode(code string) string {
	if len(code) != PairCodeLen {
		return code
	}
	return code[:PairCodeLen/2] + "-" + code[PairCodeLen/2:]
}

// NormalizePairCode strips spaces and hyphens, upper-cases, maps I/L→1 and
// O→0, and rejects U or a wrong length (design.md §4.1).
func NormalizePairCode(in string) (string, error) {
	var b strings.Builder
	for _, r := range in {
		switch r {
		case ' ', '-':
			continue
		}
		c := byte(r)
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		switch c {
		case 'I', 'L':
			c = '1'
		case 'O':
			c = '0'
		case 'U':
			return "", errors.New("crypto: pair code contains illegal character U")
		}
		if !strings.ContainsRune(Alphabet, rune(c)) {
			return "", fmt.Errorf("crypto: pair code contains illegal character %q", string(c))
		}
		b.WriteByte(c)
	}
	out := b.String()
	if len(out) != PairCodeLen {
		return "", fmt.Errorf("crypto: pair code length %d, want %d", len(out), PairCodeLen)
	}
	return out, nil
}

// PairHash returns hex(SHA256("tether-pair-v1|" + code)), the only form ever
// submitted to the relay. The input is normalized first so that display and
// canonical forms hash identically; non-normalizable input is hashed as-is.
func PairHash(code string) string {
	if n, err := NormalizePairCode(code); err == nil {
		code = n
	}
	sum := sha256.Sum256([]byte("tether-pair-v1|" + code))
	return hex.EncodeToString(sum[:])
}
