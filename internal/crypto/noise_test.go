package crypto

import (
	"bytes"
	"testing"
)

func noisePair(t *testing.T, sid string, pskI, pskR []byte) (*NoiseHandshake, *NoiseHandshake) {
	t.Helper()
	ini, err := NewNoiseHandshake(true, pskI, sid)
	if err != nil {
		t.Fatalf("initiator: %v", err)
	}
	res, err := NewNoiseHandshake(false, pskR, sid)
	if err != nil {
		t.Fatalf("responder: %v", err)
	}
	return ini, res
}

func TestNoiseSessionKeysMatch(t *testing.T) {
	sid := "sess-noise-1"
	psk, err := DerivePSK("ABCD-EFGH", sid)
	if err != nil {
		t.Fatal(err)
	}
	ini, res := noisePair(t, sid, psk, psk)

	msg1, err := ini.Write()
	if err != nil {
		t.Fatalf("msg1: %v", err)
	}
	if err := res.Read(msg1); err != nil {
		t.Fatalf("read msg1: %v", err)
	}
	msg2, err := res.Write()
	if err != nil {
		t.Fatalf("msg2: %v", err)
	}
	if err := ini.Read(msg2); err != nil {
		t.Fatalf("read msg2: %v", err)
	}
	msg3, err := ini.Write()
	if err != nil {
		t.Fatalf("msg3: %v", err)
	}
	if err := res.Read(msg3); err != nil {
		t.Fatalf("read msg3: %v", err)
	}

	ki, err := ini.SessionKey(sid)
	if err != nil {
		t.Fatalf("initiator SessionKey: %v", err)
	}
	kr, err := res.SessionKey(sid)
	if err != nil {
		t.Fatalf("responder SessionKey: %v", err)
	}
	if !bytes.Equal(ki, kr) {
		t.Fatal("session keys differ between peers")
	}
	if len(ki) != SessionKeyBytes {
		t.Fatalf("session key length = %d, want %d", len(ki), SessionKeyBytes)
	}
	if _, err := NewSession(ki, sid, "agent"); err != nil {
		t.Fatalf("NewSession from noise key: %v", err)
	}
}

func TestNoiseWrongPSKFails(t *testing.T) {
	sid := "sess-noise-2"
	pskA, _ := DerivePSK("ABCD-EFGH", sid)
	pskB, _ := DerivePSK("WXYZ-2345", sid)
	ini, res := noisePair(t, sid, pskA, pskB)

	msg1, err := ini.Write()
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Read(msg1); err != nil {
		t.Fatal(err)
	}
	msg2, err := res.Write()
	if err != nil {
		t.Fatal(err)
	}
	if err := ini.Read(msg2); err != nil {
		t.Fatal(err)
	}
	msg3, err := ini.Write()
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Read(msg3); err == nil {
		t.Fatal("msg3 with wrong PSK must fail authentication")
	}
}

func TestNoiseTranscriptTamperFails(t *testing.T) {
	sid := "sess-noise-3"
	psk, _ := DerivePSK("ABCD-EFGH", sid)
	ini, res := noisePair(t, sid, psk, psk)

	msg1, err := ini.Write()
	if err != nil {
		t.Fatal(err)
	}
	msg1[len(msg1)-1] ^= 0x01
	if err := res.Read(msg1); err == nil {
		t.Fatal("tampered msg1 must fail")
	}
}

func TestNoisePrologueMismatchFails(t *testing.T) {
	psk, _ := DerivePSK("ABCD-EFGH", "sess-a")
	ini, err := NewNoiseHandshake(true, psk, "sess-a")
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewNoiseHandshake(false, psk, "sess-b")
	if err != nil {
		t.Fatal(err)
	}
	msg1, err := ini.Write()
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Read(msg1); err == nil {
		t.Fatal("prologue mismatch must fail at msg1")
	}
}

func TestNoiseSessionKeyBeforeComplete(t *testing.T) {
	psk, _ := DerivePSK("ABCD-EFGH", "sess-x")
	ini, _ := noisePair(t, "sess-x", psk, psk)
	if _, err := ini.SessionKey("sess-x"); err == nil {
		t.Fatal("SessionKey before handshake completion must error")
	}
}
