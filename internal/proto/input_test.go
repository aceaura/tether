package proto

import (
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
