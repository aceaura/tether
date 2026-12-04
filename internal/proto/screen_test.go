package proto

import (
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
