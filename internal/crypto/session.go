package crypto

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/crypto/chacha20poly1305"
)

// Direction bytes for nonce[0] (design.md §4.2).
const (
	dirClientToAgent byte = 0x00
	dirAgentToClient byte = 0x01
)

// openLookahead bounds how far ahead of the last accepted inbound counter
// Open will probe. Accepted counters must still be strictly increasing, so
// replays and stale (out-of-order, already-passed) messages are rejected;
// the window only tolerates bounded forward reordering.
const openLookahead = 64

// ErrDestroyed is returned by Seal/Open after Destroy.
var ErrDestroyed = errors.New("crypto: session destroyed")

// Session holds the AEAD and the two directional nonce counters for one
// session. Counters must survive reconnection: resume only swaps tickets,
// never keys or counters, so the Session object is not rebuilt on reconnect
// (requirement 3A.7).
type Session struct {
	mu         sync.Mutex
	aead       cipher.AEAD
	key        []byte // private copy, zeroized by Destroy
	sid        string
	role       string
	outDir     byte
	inDir      byte
	outCounter uint64 // next outbound counter
	inLast     uint64 // last accepted inbound counter
	inSeen     bool   // whether any inbound message was accepted
	hmacSecret string
	destroyed  bool
}

// NewSession builds the ChaCha20-Poly1305 AEAD and the bidirectional counters.
// role must be "client" or "agent".
func NewSession(key []byte, sid, role string) (*Session, error) {
	if len(key) != SessionKeyBytes {
		return nil, fmt.Errorf("crypto: session key length %d, want %d", len(key), SessionKeyBytes)
	}
	var outDir, inDir byte
	switch role {
	case "client":
		outDir, inDir = dirClientToAgent, dirAgentToClient
	case "agent":
		outDir, inDir = dirAgentToClient, dirClientToAgent
	default:
		return nil, fmt.Errorf("crypto: invalid role %q", role)
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("crypto: aead: %w", err)
	}
	k := make([]byte, len(key))
	copy(k, key)
	return &Session{
		aead:       aead,
		key:        k,
		sid:        sid,
		role:       role,
		outDir:     outDir,
		inDir:      inDir,
		hmacSecret: DeriveHMACSecret(key, sid),
	}, nil
}

// nonce layout (design.md §4.2):
//
//	nonce[0]     = direction (0x00 client→agent, 0x01 agent→client)
//	nonce[1..3]  = 0x00
//	nonce[4..11] = uint64 big-endian counter
func makeNonce(dir byte, counter uint64) []byte {
	n := make([]byte, chacha20poly1305.NonceSize)
	n[0] = dir
	binary.BigEndian.PutUint64(n[4:], counter)
	return n
}

// aad = sid || nonce[0] || nonce[4..11]
func makeAAD(sid string, nonce []byte) []byte {
	aad := make([]byte, 0, len(sid)+1+8)
	aad = append(aad, sid...)
	aad = append(aad, nonce[0])
	aad = append(aad, nonce[4:]...)
	return aad
}

// Seal encrypts with the next outbound nonce and increments the counter.
func (s *Session) Seal(plaintext []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed {
		return nil, ErrDestroyed
	}
	nonce := makeNonce(s.outDir, s.outCounter)
	ct := s.aead.Seal(nil, nonce, plaintext, makeAAD(s.sid, nonce))
	s.outCounter++
	return ct, nil
}

// Open decrypts and enforces a strictly increasing inbound counter: only
// counters greater than the last accepted one are tried, so replays and
// out-of-order (already-passed) ciphertexts are rejected.
func (s *Session) Open(ciphertext []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed {
		return nil, ErrDestroyed
	}
	next := uint64(0)
	if s.inSeen {
		next = s.inLast + 1
	}
	for c := next; c < next+openLookahead; c++ {
		nonce := makeNonce(s.inDir, c)
		pt, err := s.aead.Open(nil, nonce, ciphertext, makeAAD(s.sid, nonce))
		if err == nil {
			s.inLast = c
			s.inSeen = true
			return pt, nil
		}
	}
	return nil, errors.New("crypto: open failed (bad key, replay or out-of-order)")
}

// HMACSecret returns the derived hex HMAC secret for the proto layer.
func (s *Session) HMACSecret() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hmacSecret
}

// Destroy zeroizes the key material; subsequent Seal/Open calls fail.
// Note: the AEAD's internal expanded key state cannot be reached through
// cipher.AEAD, so it is dropped for GC instead.
func (s *Session) Destroy() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.key {
		s.key[i] = 0
	}
	s.aead = nil
	s.hmacSecret = ""
	s.destroyed = true
}
