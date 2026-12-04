package crypto

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// GenerateKeyPair generates an X25519 key pair, returning the private key and
// the 32-byte public key (standard library crypto/ecdh, design.md §4.2).
func GenerateKeyPair() (*ecdh.PrivateKey, []byte, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("crypto: generate key pair: %w", err)
	}
	return priv, priv.PublicKey().Bytes(), nil
}

// DerivePSK derives the pre-shared key from the pair code:
//
//	psk = HKDF-SHA256(ikm = code, salt = "tether-psk-v1", info = sid, len = 32)
func DerivePSK(code, sid string) ([]byte, error) {
	return hkdf.Key(sha256.New, []byte(code), []byte("tether-psk-v1"), sid, SessionKeyBytes)
}

// DeriveSessionKey performs X25519 ECDH and derives the session key:
//
//	shared     = X25519(priv, peerPub)
//	sessionKey = HKDF-SHA256(ikm = shared || psk, salt = sid, info = "tether-session-v1", len = 32)
func DeriveSessionKey(priv *ecdh.PrivateKey, peerPub, psk []byte, sid string) ([]byte, error) {
	pub, err := ecdh.X25519().NewPublicKey(peerPub)
	if err != nil {
		return nil, fmt.Errorf("crypto: peer public key: %w", err)
	}
	shared, err := priv.ECDH(pub)
	if err != nil {
		return nil, fmt.Errorf("crypto: ecdh: %w", err)
	}
	ikm := make([]byte, 0, len(shared)+len(psk))
	ikm = append(ikm, shared...)
	ikm = append(ikm, psk...)
	return hkdf.Key(sha256.New, ikm, []byte(sid), "tether-session-v1", SessionKeyBytes)
}

// DeriveHMACSecret derives the proto-layer HMAC secret (hex) from the session
// key; it is never pre-shared:
//
//	hmacSecret = hex(HKDF-SHA256(ikm = sessionKey, salt = sid, info = "tether-hmac-v1", len = 32))
func DeriveHMACSecret(sessionKey []byte, sid string) string {
	// A 32-byte output can never exceed HKDF's length limit (255*HashLen),
	// so hkdf.Key cannot fail here.
	k, _ := hkdf.Key(sha256.New, sessionKey, []byte(sid), "tether-hmac-v1", SessionKeyBytes)
	return hex.EncodeToString(k)
}
