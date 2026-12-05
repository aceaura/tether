package proto

import (
	"strings"
	"testing"
	"time"
)

func sampleInput() Input {
	return Input{
		ID:     NewID(),
		TS:     time.Now().Unix(),
		Client: "harness",
		Events: []InputEvent{
			{Type: "key", Mods: []string{"ctrl"}, Key: "c", Action: "down"},
			{Type: "text", Text: "hi"},
			{Type: "mouse_move", X: -10, Y: 20},
		},
		Timeout: DefaultOpTimeout,
	}
}

func TestInputSignVerify(t *testing.T) {
	const secret = "s3cret"
	c := sampleInput()
	SignInput(secret, &c)
	if err := VerifyInput(secret, c); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if VerifyInput("other", c) == nil {
		t.Fatal("wrong secret accepted")
	}
	tamper := []func(*Input){
		func(c *Input) { c.ID = "x" },
		func(c *Input) { c.Client = "x" },
		func(c *Input) { c.Timeout = 99 },
		func(c *Input) { c.Events[1].Text = "bye" },
		func(c *Input) { c.Events[2].X = 1 },
		func(c *Input) { c.Events = nil },
	}
	for i, f := range tamper {
		bad := sampleInput()
		bad.ID, bad.TS = c.ID, c.TS
		bad.Sig = c.Sig
		f(&bad)
		if VerifyInput(secret, bad) == nil {
			t.Fatalf("tamper %d accepted", i)
		}
	}
	for _, off := range []time.Duration{MaxClockSkew + time.Second, -(MaxClockSkew + time.Second)} {
		stale := sampleInput()
		stale.TS = time.Now().Add(off).Unix()
		SignInput(secret, &stale)
		if VerifyInput(secret, stale) == nil {
			t.Fatalf("stale ts %s accepted", off)
		}
	}
}

// TestInputPurpose covers the purpose field: it is signed, tampering breaks
// verification, and an empty purpose keeps the pre-purpose payload so mixed
// old/new deployments still verify.
func TestInputPurpose(t *testing.T) {
	const secret = "s3cret"
	withPurpose := sampleInput()
	withPurpose.Purpose = "打开记事本并粘贴地址"
	SignInput(secret, &withPurpose)
	if err := VerifyInput(secret, withPurpose); err != nil {
		t.Fatalf("verify with purpose: %v", err)
	}
	tampered := withPurpose
	tampered.Purpose = "偷偷做别的事"
	if VerifyInput(secret, tampered) == nil {
		t.Fatal("tampered purpose accepted")
	}

	empty := sampleInput()
	empty.ID, empty.TS = withPurpose.ID, withPurpose.TS
	if got, want := len(strings.Split(inputPayload(empty), "|")), 5; got != want {
		t.Fatalf("empty purpose payload has %d fields, want %d (legacy shape)", got, want)
	}
	if got, want := len(strings.Split(inputPayload(withPurpose), "|")), 6; got != want {
		t.Fatalf("purpose payload has %d fields, want %d", got, want)
	}

	long := sampleInput()
	long.Purpose = strings.Repeat("用", MaxPurposeRunes+50)
	if got := len([]rune(ClampPurpose(long.Purpose))); got != MaxPurposeRunes {
		t.Fatalf("clamped purpose has %d runes, want %d", got, MaxPurposeRunes)
	}
	if got := ClampPurpose("a\nb\tc"); got != "a b c" {
		t.Fatalf("control chars not neutralized: %q", got)
	}
}

func TestInputResultSignVerify(t *testing.T) {
	const secret = "s3cret"
	r := InputResult{ID: NewID(), TS: time.Now().Unix(), ExitCode: 0, Injected: 3, DurationMs: 12}
	SignInputResult(secret, &r)
	if !VerifyInputResult(secret, r) {
		t.Fatal("verify failed")
	}
	for _, f := range []func(*InputResult){
		func(r *InputResult) { r.Injected = 4 },
		func(r *InputResult) { r.ExitCode = 1 },
		func(r *InputResult) { r.Rejected = "policy_readonly" },
		func(r *InputResult) { r.DurationMs = 13 },
	} {
		bad := r
		f(&bad)
		if VerifyInputResult(secret, bad) {
			t.Fatal("tampered result accepted")
		}
	}
}
