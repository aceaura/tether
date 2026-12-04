package proto

import (
	"strconv"
	"testing"
	"time"
)

func TestScreenSignVerify(t *testing.T) {
	const secret = "s3cret"
	c := Screen{ID: NewID(), TS: time.Now().Unix(), Client: "harness", Monitor: 1, Timeout: DefaultOpTimeout}
	SignScreen(secret, &c)
	if err := VerifyScreen(secret, c); err != nil {
		t.Fatalf("verify: %v", err)
	}
	for _, f := range []func(*Screen){
		func(c *Screen) { c.Monitor = 2 },
		func(c *Screen) { c.Client = "x" },
		func(c *Screen) { c.Timeout = 1 },
	} {
		bad := c
		f(&bad)
		if VerifyScreen(secret, bad) == nil {
			t.Fatal("tampered screen accepted")
		}
	}
	for _, off := range []time.Duration{MaxClockSkew + time.Second, -(MaxClockSkew + time.Second)} {
		stale := c
		stale.TS = time.Now().Add(off).Unix()
		SignScreen(secret, &stale)
		if VerifyScreen(secret, stale) == nil {
			t.Fatalf("stale ts %s accepted", off)
		}
	}
}

func TestScreenPresetLadder(t *testing.T) {
	want := []struct{ longEdge, budget int }{
		{1568, 256 << 10},
		{2048, 1 << 20},
		{3136, 2 << 20},
		{0, 4 << 20},
	}
	prevEdge, prevBudget := 0, 0
	for lvl, w := range want {
		edge, budget, ok := ScreenPreset(lvl)
		if !ok || edge != w.longEdge || budget != w.budget {
			t.Fatalf("level %d: got (%d,%d,%v), want (%d,%d,true)", lvl, edge, budget, ok, w.longEdge, w.budget)
		}
		if budget < prevBudget || (edge != 0 && prevEdge != 0 && edge < prevEdge) {
			t.Fatalf("level %d not monotonic: edge %d->%d budget %d->%d", lvl, prevEdge, edge, prevBudget, budget)
		}
		prevEdge, prevBudget = edge, budget
	}
	for _, lvl := range []int{-1, MaxScreenLevel + 1, 99} {
		if _, _, ok := ScreenPreset(lvl); ok {
			t.Fatalf("level %d accepted", lvl)
		}
	}
}

func TestScreenPayloadLevelZeroCompat(t *testing.T) {
	c := Screen{ID: "id1", TS: 1700000000, Client: "harness", Monitor: 1, Timeout: 30}
	// Golden: byte-identical to the pre-ladder payload format.
	const old = "id1|1700000000|harness|1|30"
	if got := screenPayload(c); got != old {
		t.Fatalf("level 0 payload changed: %q", got)
	}
	c.Level = 2
	if got := screenPayload(c); got != old+"|2" {
		t.Fatalf("level 2 payload: %q", got)
	}
	// A signature produced by a pre-ladder peer over the old payload must
	// still verify (mixed-version default captures).
	legacy := Screen{ID: "id1", TS: 1700000000, Client: "harness", Monitor: 1, Timeout: 30}
	legacy.TS = time.Now().Unix()
	legacy.Sig = Sign("s3cret", "id1|"+strconv.FormatInt(legacy.TS, 10)+"|harness|1|30")
	if err := VerifyScreen("s3cret", legacy); err != nil {
		t.Fatalf("legacy signature must verify: %v", err)
	}
	r := ScreenResult{ID: "id2", TS: 1700000001, ExitCode: 0, PNG: "AA", SHA256: "ab", Width: 10, Height: 20, Monitor: 0, DurationMs: 5}
	const oldRes = "id2|1700000001|0|AA|ab|10|20|0||5"
	if got := screenResultPayload(r); got != oldRes {
		t.Fatalf("level 0 result payload changed: %q", got)
	}
	r.Level = 3
	if got := screenResultPayload(r); got != oldRes+"|3" {
		t.Fatalf("level 3 result payload: %q", got)
	}
}

func TestScreenLevelSigned(t *testing.T) {
	const secret = "s3cret"
	c := Screen{ID: NewID(), TS: time.Now().Unix(), Monitor: 0, Timeout: DefaultOpTimeout, Level: 2}
	SignScreen(secret, &c)
	if err := VerifyScreen(secret, c); err != nil {
		t.Fatalf("verify: %v", err)
	}
	bad := c
	bad.Level = 3
	if VerifyScreen(secret, bad) == nil {
		t.Fatal("tampered level accepted")
	}
	bad = c
	bad.Level = 0 // downgrade replay must break the signature
	if VerifyScreen(secret, bad) == nil {
		t.Fatal("level downgrade accepted")
	}
	r := ScreenResult{ID: NewID(), TS: time.Now().Unix(), PNG: "AA", SHA256: "ab", Width: 1, Height: 1, Level: 3}
	SignScreenResult(secret, &r)
	if !VerifyScreenResult(secret, r) {
		t.Fatal("result verify failed")
	}
	badRes := r
	badRes.Level = 1
	if VerifyScreenResult(secret, badRes) {
		t.Fatal("tampered result level accepted")
	}
}

func TestScreenResultSignVerify(t *testing.T) {
	const secret = "s3cret"
	r := ScreenResult{
		ID: NewID(), TS: time.Now().Unix(), ExitCode: 0,
		PNG: "iVBORw0KGgo=", SHA256: "abcd", Width: 1920, Height: 1080, Monitor: 0, DurationMs: 40,
	}
	SignScreenResult(secret, &r)
	if !VerifyScreenResult(secret, r) {
		t.Fatal("verify failed")
	}
	for _, f := range []func(*ScreenResult){
		func(r *ScreenResult) { r.PNG = "AAAA" },
		func(r *ScreenResult) { r.SHA256 = "ffff" },
		func(r *ScreenResult) { r.Width = 1 },
		func(r *ScreenResult) { r.Height = 1 },
		func(r *ScreenResult) { r.Monitor = 1 },
		func(r *ScreenResult) { r.Rejected = "screen_too_large" },
	} {
		bad := r
		f(&bad)
		if VerifyScreenResult(secret, bad) {
			t.Fatal("tampered screen result accepted")
		}
	}
}
