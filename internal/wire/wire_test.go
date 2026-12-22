package wire

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"math/rand"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/transport"
)

func testBytes(n int) []byte {
	r := rand.New(rand.NewSource(1))
	b := make([]byte, n)
	r.Read(b)
	return b
}

func dataFrames(t *testing.T, sid, mid string, ct []byte) []Frame {
	t.Helper()
	frames, err := Split(sid, mid, ct)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	return frames
}

func TestFrameSizeUnderLimit(t *testing.T) {
	f := Frame{
		T:     TypeData,
		Sid:   strings.Repeat("s", 32),
		MsgID: strings.Repeat("m", 32),
		Seq:   0,
		Last:  true,
		Body:  base64.StdEncoding.EncodeToString(testBytes(ChunkBytes)),
	}
	b, err := Encode(f)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) >= MaxFrameBytes {
		t.Fatalf("encoded frame %d bytes, must be < MaxFrameBytes %d", len(b), MaxFrameBytes)
	}
	// Since v2 the sender fragments WS messages into ≤WSFrameBytes frames, so a
	// full chunk frame may use most of the 128 KB message budget; only headroom
	// for the JSON envelope overhead is required.
	marginPct := (MaxFrameBytes - len(b)) * 100 / MaxFrameBytes
	if marginPct <= 5 {
		t.Fatalf("margin %d%%, must be > 5%%", marginPct)
	}
}

func TestValidateRejectsMissingFields(t *testing.T) {
	bad := []Frame{
		{T: TypeData, MsgID: "m", Body: base64.StdEncoding.EncodeToString([]byte("x"))},              // no sid
		{T: TypeData, Sid: "s", Body: base64.StdEncoding.EncodeToString([]byte("x"))},                // no mid
		{T: TypePair, V: ProtocolVersion, PubKey: "pk"},                                              // no ph
		{T: TypeHS, Seq: HSMsg1, Body: base64.StdEncoding.EncodeToString([]byte("x"))},               // no sid
		{T: TypeHS, Sid: "s", Seq: 0, Body: base64.StdEncoding.EncodeToString([]byte("x"))},          // seq below 1
		{T: TypeHS, Sid: "s", Seq: HSMsg3 + 1, Body: base64.StdEncoding.EncodeToString([]byte("x"))}, // seq above 3
		{T: TypeHS, Sid: "s", Seq: HSMsg2},                                                           // empty body
	}
	for i, f := range bad {
		if err := f.Validate(); err == nil {
			t.Fatalf("case %d: Validate accepted frame with missing fields: %+v", i, f)
		}
	}
}

// v2 (§4.5): hello/pair no longer require pk; paired requires sid/tk/role
// with pek optional; hs requires sid, seq 1..3 and a base64 body.
func TestValidateV2HandshakeFrames(t *testing.T) {
	good := []Frame{
		{T: TypeHello, V: ProtocolVersion, PairHash: "ph", TTLSec: 3600},
		{T: TypePair, V: ProtocolVersion, PairHash: "ph"},
		{T: TypeHelloOK, Sid: "s", ExpireAt: 1},
		{T: TypePaired, Sid: "s", Ticket: "tk", Role: "agent"},
		{T: TypePaired, Sid: "s", Ticket: "tk", Role: "client", PeerKey: base64.StdEncoding.EncodeToString([]byte("msg1"))},
		{T: TypeHS, Sid: "s", Seq: HSMsg1, Body: base64.StdEncoding.EncodeToString([]byte("msg1"))},
		{T: TypeHS, Sid: "s", Seq: HSMsg3, Body: base64.StdEncoding.EncodeToString([]byte("msg3"))},
	}
	for i, f := range good {
		if err := f.Validate(); err != nil {
			t.Fatalf("case %d: Validate rejected valid v2 frame %+v: %v", i, f, err)
		}
	}
}

func TestSplitSingleChunk(t *testing.T) {
	frames := dataFrames(t, "sid", "mid", []byte("small ciphertext"))
	if len(frames) != 1 {
		t.Fatalf("got %d frames, want 1", len(frames))
	}
	if !frames[0].Last || frames[0].Seq != 0 {
		t.Fatalf("single chunk: Last=%v Seq=%d, want true/0", frames[0].Last, frames[0].Seq)
	}
	if frames[0].T != TypeData || frames[0].Sid != "sid" || frames[0].MsgID != "mid" {
		t.Fatalf("unexpected frame fields: %+v", frames[0])
	}
}

func TestSplitManyChunks(t *testing.T) {
	ct := testBytes(100 * 1024) // 100 KB → ceil(102400/90000) = 2 frames
	frames := dataFrames(t, "sid", "mid", ct)
	if len(frames) != 2 {
		t.Fatalf("got %d frames, want 2", len(frames))
	}
	var joined []byte
	for i, f := range frames {
		if f.Seq != i {
			t.Fatalf("frame %d has Seq %d", i, f.Seq)
		}
		if f.Last != (i == len(frames)-1) {
			t.Fatalf("frame %d Last=%v, only the final frame may be Last", i, f.Last)
		}
		raw, err := base64.StdEncoding.DecodeString(f.Body)
		if err != nil {
			t.Fatalf("frame %d body: %v", i, err)
		}
		joined = append(joined, raw...)
	}
	if !bytes.Equal(joined, ct) {
		t.Fatalf("reassembled chunks differ from original ciphertext")
	}
}

func TestSplitExceedsMaxChunks(t *testing.T) {
	ct := make([]byte, (MaxChunksPerMsg+1)*ChunkBytes)
	if _, err := Split("sid", "mid", ct); err == nil {
		t.Fatalf("Split accepted more than MaxChunksPerMsg chunks")
	}
}

func TestReassembleInOrder(t *testing.T) {
	ct := testBytes(3*ChunkBytes + 123)
	frames := dataFrames(t, "sid", "mid-inorder", ct)
	r := NewReassembler(time.Now)
	for i, f := range frames {
		out, done, err := r.Add(f)
		if err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
		if i < len(frames)-1 {
			if done {
				t.Fatalf("Add %d reported complete before the last frame", i)
			}
			continue
		}
		if !done || !bytes.Equal(out, ct) {
			t.Fatalf("final Add: done=%v, bytes equal=%v", done, bytes.Equal(out, ct))
		}
	}
	if r.Pending() != 0 {
		t.Fatalf("Pending = %d after completion, want 0", r.Pending())
	}
}

func TestReassembleOutOfOrder(t *testing.T) {
	ct := testBytes(4*ChunkBytes + 7)
	frames := dataFrames(t, "sid", "mid-shuffled", ct)
	shuffled := append([]Frame(nil), frames...)
	rnd := rand.New(rand.NewSource(42))
	rnd.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	r := NewReassembler(time.Now)
	var out []byte
	done := false
	for _, f := range shuffled {
		b, ok, err := r.Add(f)
		if err != nil {
			t.Fatalf("Add seq %d: %v", f.Seq, err)
		}
		if ok {
			out, done = b, true
		}
	}
	if !done || !bytes.Equal(out, ct) {
		t.Fatalf("shuffled reassembly failed: done=%v equal=%v", done, bytes.Equal(out, ct))
	}
}

func TestReassembleTimeout(t *testing.T) {
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	r := NewReassembler(clock)
	ct := testBytes(2 * ChunkBytes)
	frames := dataFrames(t, "sid", "mid-timeout", ct)
	// Feed only the first chunk; the last one never arrives.
	if _, done, err := r.Add(frames[0]); err != nil || done {
		t.Fatalf("Add first: done=%v err=%v", done, err)
	}
	if r.Pending() != 1 {
		t.Fatalf("Pending = %d, want 1", r.Pending())
	}
	now = now.Add(ReassembleTimeout + time.Second)
	expired := r.Sweep()
	if len(expired) != 1 || expired[0] != "mid-timeout" {
		t.Fatalf("Sweep = %v, want [mid-timeout]", expired)
	}
	if r.Pending() != 0 {
		t.Fatalf("Pending = %d after Sweep, want 0", r.Pending())
	}
}

func TestReassembleDuplicateChunk(t *testing.T) {
	ct := testBytes(2*ChunkBytes + 5)
	frames := dataFrames(t, "sid", "mid-dup", ct)
	r := NewReassembler(time.Now)
	if _, _, err := r.Add(frames[0]); err != nil {
		t.Fatalf("Add 0: %v", err)
	}
	// Duplicate seq 0 must be idempotent.
	if _, done, err := r.Add(frames[0]); err != nil || done {
		t.Fatalf("duplicate Add: done=%v err=%v", done, err)
	}
	var out []byte
	done := false
	for _, f := range frames[1:] {
		b, ok, err := r.Add(f)
		if err != nil {
			t.Fatalf("Add seq %d: %v", f.Seq, err)
		}
		if ok {
			out, done = b, true
		}
	}
	if !done || !bytes.Equal(out, ct) {
		t.Fatalf("final Add: done=%v equal=%v", done, bytes.Equal(out, ct))
	}
}

func TestDedupeSeen(t *testing.T) {
	now := time.Unix(2000, 0)
	clock := func() time.Time { return now }
	d := NewDedupe(DedupeWindow, clock)
	if d.Seen("msg-1") {
		t.Fatalf("first Seen returned true")
	}
	if !d.Seen("msg-1") {
		t.Fatalf("second Seen returned false")
	}
	now = now.Add(DedupeWindow + time.Second)
	d.Sweep()
	if d.Seen("msg-1") {
		t.Fatalf("Seen after Sweep returned true")
	}
}

func TestKeepalivePingOnIdle(t *testing.T) {
	pings := make(chan Frame, 4)
	k := NewKeepalive(func(f Frame) error {
		pings <- f
		return nil
	}, 30*time.Millisecond, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go k.Run(ctx)
	select {
	case f := <-pings:
		if f.T != TypePing {
			t.Fatalf("sent frame type %q, want ping", f.T)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no ping sent while idle")
	}
}

func TestKeepaliveTrafficDoesNotSuppressPing(t *testing.T) {
	var count atomic.Int32
	k := NewKeepalive(func(f Frame) error {
		count.Add(1)
		return nil
	}, 50*time.Millisecond, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	go k.Run(ctx)
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		k.Touch()
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if n := count.Load(); n == 0 {
		t.Fatal("continuous Touch suppressed the periodic ping")
	}
}

func TestKeepalivePongTimeout(t *testing.T) {
	var pings atomic.Int32
	k := NewKeepalive(func(f Frame) error {
		pings.Add(1)
		return nil // pong never comes
	}, 20*time.Millisecond, 60*time.Millisecond)
	errCh := make(chan error, 1)
	go func() { errCh <- k.Run(context.Background()) }()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatalf("Run returned nil despite missing pong")
		}
		if pings.Load() == 0 {
			t.Fatalf("Run failed without sending a ping")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Run did not return on pong timeout")
	}
}

// codecSessions builds a client/agent session pair sharing one random key.
func codecSessions(t *testing.T, sid string) (*crypto.Session, *crypto.Session) {
	t.Helper()
	key := testBytes(crypto.SessionKeyBytes)
	client, err := crypto.NewSession(key, sid, "client")
	if err != nil {
		t.Fatalf("client NewSession: %v", err)
	}
	agent, err := crypto.NewSession(key, sid, "agent")
	if err != nil {
		t.Fatalf("agent NewSession: %v", err)
	}
	return client, agent
}

func TestCodecRoundTrip(t *testing.T) {
	sid := "sid-codec"
	client, agent := codecSessions(t, sid)
	// Large body forces multiple chunks through the full path.
	e := transport.Envelope{
		Kind: transport.KindCmd,
		Body: json.RawMessage(`"` + strings.Repeat("a", 200000) + `"`),
	}
	frames, err := Marshal(client, sid, e)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if len(frames) < 2 {
		t.Fatalf("expected multiple frames for a 200 KB body, got %d", len(frames))
	}
	r := NewReassembler(time.Now)
	var ct []byte
	for _, f := range frames {
		// Frames must survive the wire encode/decode path unchanged.
		b, err := Encode(f)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		got, err := Decode(b)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		out, done, err := r.Add(got)
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if done {
			ct = out
		}
	}
	if ct == nil {
		t.Fatalf("message never completed reassembly")
	}
	back, err := Unmarshal(agent, ct)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if back.Kind != e.Kind || !bytes.Equal(back.Body, e.Body) {
		t.Fatalf("round trip mismatch: kind %q vs %q", back.Kind, e.Kind)
	}
}

func TestCodecTamperedChunkFails(t *testing.T) {
	sid := "sid-tamper"
	client, agent := codecSessions(t, sid)
	e := transport.Envelope{Kind: transport.KindRes, Body: json.RawMessage(`{"id":"x"}`)}
	frames, err := Marshal(client, sid, e)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	// Flip one byte inside the first chunk's ciphertext.
	raw, err := base64.StdEncoding.DecodeString(frames[0].Body)
	if err != nil {
		t.Fatalf("decode body: %v", err)
	}
	raw[0] ^= 0xFF
	frames[0].Body = base64.StdEncoding.EncodeToString(raw)
	var ct []byte
	for _, f := range frames {
		b, err := base64.StdEncoding.DecodeString(f.Body)
		if err != nil {
			t.Fatalf("decode body: %v", err)
		}
		ct = append(ct, b...)
	}
	if _, err := Unmarshal(agent, ct); err == nil {
		t.Fatalf("Unmarshal accepted a tampered chunk")
	}
}

func TestFrameLongRoundTrip(t *testing.T) {
	hello := Frame{T: TypeHello, V: ProtocolVersion, PairHash: "ph", Long: true}
	b, err := Encode(hello)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !strings.Contains(string(b), `"long":true`) {
		t.Fatalf("encoded hello missing long: %s", b)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if !got.Long {
		t.Fatalf("decoded hello lost long")
	}

	plain := Frame{T: TypeHello, V: ProtocolVersion, PairHash: "ph"}
	b, err = Encode(plain)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if strings.Contains(string(b), "long") {
		t.Fatalf("short-lived hello must omit long: %s", b)
	}
	got, err = Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Long {
		t.Fatalf("short-lived hello decoded as long")
	}

	paired := Frame{T: TypePaired, Sid: "s", Ticket: "tk", Role: "agent", Long: true, ExpireAt: 42}
	b, err = Encode(paired)
	if err != nil {
		t.Fatalf("Encode paired: %v", err)
	}
	got, err = Decode(b)
	if err != nil {
		t.Fatalf("Decode paired: %v", err)
	}
	if !got.Long || got.ExpireAt != 42 {
		t.Fatalf("paired echo lost long/exp: %+v", got)
	}
}
