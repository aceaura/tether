package crypto

import (
	"crypto/hkdf"
	"crypto/sha256"
	"fmt"

	"github.com/flynn/noise"
)

var noiseSuite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

// NoiseHandshake drives the v1 Noise_XXpsk3 handshake (design.md §4.5).
// The PSK derived from the pair code is mixed in at msg3, binding the
// handshake against MITM; static keys are exchanged and authenticated.
type NoiseHandshake struct {
	hs  *noise.HandshakeState
	cs1 *noise.CipherState
	cs2 *noise.CipherState
}

// NewNoiseHandshake builds an XXpsk3 state machine. The prologue binds the
// session id; the static keypair is generated internally.
func NewNoiseHandshake(initiator bool, psk []byte, sid string) (*NoiseHandshake, error) {
	if len(psk) != SessionKeyBytes {
		return nil, fmt.Errorf("crypto: noise psk must be %d bytes, got %d", SessionKeyBytes, len(psk))
	}
	kp, err := noiseSuite.GenerateKeypair(nil)
	if err != nil {
		return nil, fmt.Errorf("crypto: noise static keypair: %w", err)
	}
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:           noiseSuite,
		Pattern:               noise.HandshakeXX,
		Initiator:             initiator,
		StaticKeypair:         kp,
		PresharedKey:          psk,
		PresharedKeyPlacement: 3,
		Prologue:              []byte("tether-noise-v1|" + sid),
	})
	if err != nil {
		return nil, fmt.Errorf("crypto: noise handshake state: %w", err)
	}
	return &NoiseHandshake{hs: hs}, nil
}

// Write produces the next handshake message.
func (n *NoiseHandshake) Write() ([]byte, error) {
	if n.cs1 != nil {
		return nil, fmt.Errorf("crypto: noise handshake already complete")
	}
	msg, cs1, cs2, err := n.hs.WriteMessage(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("crypto: noise write: %w", err)
	}
	if cs1 != nil {
		n.cs1, n.cs2 = cs1, cs2
	}
	return msg, nil
}

// Read consumes a peer handshake message; a wrong PSK or tampered transcript
// fails here.
func (n *NoiseHandshake) Read(msg []byte) error {
	if n.cs1 != nil {
		return fmt.Errorf("crypto: noise handshake already complete")
	}
	_, cs1, cs2, err := n.hs.ReadMessage(nil, msg)
	if err != nil {
		return fmt.Errorf("crypto: noise read: %w", err)
	}
	if cs1 != nil {
		n.cs1, n.cs2 = cs1, cs2
	}
	return nil
}

// SessionKey derives the tether session key after the handshake completes:
//
//	sessionKey = HKDF-SHA256(ikm = c1key || c2key, salt = sid, info = "tether-session-v1", len = 32)
//
// The result feeds NewSession / DeriveHMACSecret exactly as the MVP key did.
func (n *NoiseHandshake) SessionKey(sid string) ([]byte, error) {
	if n.cs1 == nil || n.cs2 == nil {
		return nil, fmt.Errorf("crypto: noise handshake not complete")
	}
	k1, k2 := n.cs1.UnsafeKey(), n.cs2.UnsafeKey()
	ikm := make([]byte, 0, len(k1)+len(k2))
	ikm = append(ikm, k1[:]...)
	ikm = append(ikm, k2[:]...)
	return hkdf.Key(sha256.New, ikm, []byte(sid), "tether-session-v1", SessionKeyBytes)
}
