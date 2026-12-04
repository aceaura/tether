package crypto

import (
	"bytes"
	"strings"
	"testing"
)

// deriveSessions runs the full handshake for both sides with the given code
// and sid, returning the client and agent sessions.
func deriveSessions(t *testing.T, code, sid string) (*Session, *Session) {
	t.Helper()
	clientPriv, clientPub, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("client GenerateKeyPair: %v", err)
	}
	agentPriv, agentPub, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("agent GenerateKeyPair: %v", err)
	}
	psk, err := DerivePSK(code, sid)
	if err != nil {
		t.Fatalf("DerivePSK: %v", err)
	}
	clientKey, err := DeriveSessionKey(clientPriv, agentPub, psk, sid)
	if err != nil {
		t.Fatalf("client DeriveSessionKey: %v", err)
	}
	agentKey, err := DeriveSessionKey(agentPriv, clientPub, psk, sid)
	if err != nil {
		t.Fatalf("agent DeriveSessionKey: %v", err)
	}
	if !bytes.Equal(clientKey, agentKey) {
		t.Fatalf("session keys differ")
	}
	client, err := NewSession(clientKey, sid, "client")
	if err != nil {
		t.Fatalf("client NewSession: %v", err)
	}
	agent, err := NewSession(agentKey, sid, "agent")
	if err != nil {
		t.Fatalf("agent NewSession: %v", err)
	}
	return client, agent
}

func TestPairCodeAlphabet(t *testing.T) {
	for i := 0; i < 1000; i++ {
		code, err := NewPairCode()
		if err != nil {
			t.Fatalf("NewPairCode: %v", err)
		}
		if len(code) != PairCodeLen {
			t.Fatalf("code %q length %d, want %d", code, len(code), PairCodeLen)
		}
		for _, c := range code {
			if !strings.ContainsRune(Alphabet, c) {
				t.Fatalf("code %q contains character %q outside Alphabet", code, string(c))
			}
		}
	}
}

func TestNormalizePairCode(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"abcd-efgh", "ABCDEFGH", false},
		{"ab cd ef gh", "ABCDEFGH", false},
		{"ABCD-EFGH", "ABCDEFGH", false},
		{"ABCDEFGU", "", true}, // U is illegal
		{"abcu-efgh", "", true},
		{"ABCDEFG", "", true},            // too short
		{"ABCDEFGHI", "", true},          // too long
		{"IBCD-EFGH", "1BCDEFGH", false}, // I → 1
		{"LBCD-EFGH", "1BCDEFGH", false}, // L → 1
		{"OBCD-EFGH", "0BCDEFGH", false}, // O → 0
		{"0BCD-EFGH", "0BCDEFGH", false},
	}
	for _, c := range cases {
		got, err := NormalizePairCode(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("NormalizePairCode(%q) = %q, want error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizePairCode(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("NormalizePairCode(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// Display form round trip: abcd-efgh normalizes then formats to ABCD-EFGH.
	n, err := NormalizePairCode("abcd-efgh")
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got := FormatPairCode(n); got != "ABCD-EFGH" {
		t.Fatalf("FormatPairCode = %q, want ABCD-EFGH", got)
	}
}

func TestPairHashStable(t *testing.T) {
	a := PairHash("ABCDEFGH")
	b := PairHash("ABCDEFGH")
	if a != b {
		t.Fatalf("same code produced different hashes")
	}
	if len(a) != 64 {
		t.Fatalf("hash length %d, want 64 hex chars", len(a))
	}
	// Hash is identical before and after normalization.
	if got := PairHash("abcd-efgh"); got != a {
		t.Fatalf("hash of display form differs from canonical form")
	}
	if got := PairHash("ab cd ef gh"); got != a {
		t.Fatalf("hash of spaced form differs from canonical form")
	}
	if PairHash("ABCDEFGJ") == a {
		t.Fatalf("different codes produced the same hash")
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	client, agent := deriveSessions(t, "ABCDEFGH", "sid-roundtrip")
	msg := []byte("hello from client")
	ct, err := client.Seal(msg)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	pt, err := agent.Open(ct)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(pt, msg) {
		t.Fatalf("round trip mismatch: %q", pt)
	}
	// Reverse direction too.
	reply := []byte("hello from agent")
	ct2, err := agent.Seal(reply)
	if err != nil {
		t.Fatalf("agent Seal: %v", err)
	}
	pt2, err := client.Open(ct2)
	if err != nil {
		t.Fatalf("client Open: %v", err)
	}
	if !bytes.Equal(pt2, reply) {
		t.Fatalf("reverse round trip mismatch: %q", pt2)
	}
	if client.HMACSecret() != agent.HMACSecret() {
		t.Fatalf("HMAC secrets differ between sides")
	}
}

func TestWrongCodeFailsToOpen(t *testing.T) {
	code, err := NewPairCode()
	if err != nil {
		t.Fatalf("NewPairCode: %v", err)
	}
	// Flip one character of the code.
	flipped := []byte(code)
	if flipped[0] == '0' {
		flipped[0] = '1'
	} else {
		flipped[0] = '0'
	}
	client, _ := deriveSessions(t, code, "sid-wrongcode")
	_, agent := deriveSessions(t, string(flipped), "sid-wrongcode")
	ct, err := client.Seal([]byte("secret"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := agent.Open(ct); err == nil {
		t.Fatalf("Open succeeded with a wrong pair code; implicit handshake must fail")
	}
}

func TestNonceMonotonic(t *testing.T) {
	client, agent := deriveSessions(t, "ABCDEFGH", "sid-monotonic")
	var cts [][]byte
	for i := 0; i < 3; i++ {
		if got := client.outCounter; got != uint64(i) {
			t.Fatalf("before seal %d: outCounter = %d, want %d", i, got, i)
		}
		ct, err := client.Seal([]byte("same plaintext"))
		if err != nil {
			t.Fatalf("Seal %d: %v", i, err)
		}
		cts = append(cts, ct)
	}
	if client.outCounter != 3 {
		t.Fatalf("after 3 seals: outCounter = %d, want 3", client.outCounter)
	}
	for i := 0; i < 3; i++ {
		for j := i + 1; j < 3; j++ {
			if bytes.Equal(cts[i], cts[j]) {
				t.Fatalf("ciphertexts %d and %d identical despite distinct nonces", i, j)
			}
		}
	}
	for i, ct := range cts {
		if _, err := agent.Open(ct); err != nil {
			t.Fatalf("Open %d: %v", i, err)
		}
	}
}

func TestReplayRejected(t *testing.T) {
	client, agent := deriveSessions(t, "ABCDEFGH", "sid-replay")
	ct, err := client.Seal([]byte("once"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := agent.Open(ct); err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := agent.Open(ct); err == nil {
		t.Fatalf("replayed ciphertext accepted")
	}
}

func TestOutOfOrderRejected(t *testing.T) {
	client, agent := deriveSessions(t, "ABCDEFGH", "sid-order")
	ct0, err := client.Seal([]byte("first"))
	if err != nil {
		t.Fatalf("Seal 0: %v", err)
	}
	ct1, err := client.Seal([]byte("second"))
	if err != nil {
		t.Fatalf("Seal 1: %v", err)
	}
	// Open the second message first (counter 1), then the first (counter 0):
	// the latter must be rejected because accepted counters strictly increase.
	if _, err := agent.Open(ct1); err != nil {
		t.Fatalf("Open second: %v", err)
	}
	if _, err := agent.Open(ct0); err == nil {
		t.Fatalf("stale out-of-order ciphertext accepted")
	}
}

func TestDirectionSeparation(t *testing.T) {
	client, agent := deriveSessions(t, "ABCDEFGH", "sid-direction")
	if client.outDir != 0x00 || agent.outDir != 0x01 {
		t.Fatalf("direction bytes: client=%#x agent=%#x, want 0x00/0x01", client.outDir, agent.outDir)
	}
	ct, err := client.Seal([]byte("client traffic"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	// Cross-direction decryption must fail: client cannot open its own traffic.
	if _, err := client.Open(ct); err == nil {
		t.Fatalf("client opened client→agent ciphertext; directions not separated")
	}
	if _, err := agent.Open(ct); err != nil {
		t.Fatalf("agent failed to open client→agent ciphertext: %v", err)
	}
}

func TestDestroyZeroizes(t *testing.T) {
	client, _ := deriveSessions(t, "ABCDEFGH", "sid-destroy")
	client.Destroy()
	for _, b := range client.key {
		if b != 0 {
			t.Fatalf("key not zeroized after Destroy")
		}
	}
	if _, err := client.Seal([]byte("x")); err == nil {
		t.Fatalf("Seal after Destroy succeeded")
	}
	if _, err := client.Open([]byte("x")); err == nil {
		t.Fatalf("Open after Destroy succeeded")
	}
}

func TestTicketHashNotReversible(t *testing.T) {
	tk, err := NewTicket()
	if err != nil {
		t.Fatalf("NewTicket: %v", err)
	}
	h := TicketHash(tk)
	if len(h) != 64 {
		t.Fatalf("ticket hash length %d, want 64 hex chars", len(h))
	}
	if h == tk {
		t.Fatalf("hash equals the ticket itself")
	}
	if TicketHash(tk) != h {
		t.Fatalf("hash not stable")
	}
	tk2, err := NewTicket()
	if err != nil {
		t.Fatalf("NewTicket 2: %v", err)
	}
	if tk2 == tk {
		t.Fatalf("two tickets identical")
	}
	if TicketHash(tk2) == h {
		t.Fatalf("different tickets produced the same hash")
	}
}
