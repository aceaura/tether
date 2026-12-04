package stub_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/transport/stub"
	"github.com/aceaura/tether/internal/transport/wss"
)

// TestStubPairAndDataRoundTrip exercises the stub relay end to end:
// hello/pair slot registration, Noise handshake and an authed data frame.
func TestStubPairAndDataRoundTrip(t *testing.T) {
	r := stub.NewRelay(t)
	code, err := crypto.NewPairCode()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	opts := wss.Options{
		Backoff:       func(int) time.Duration { return 10 * time.Millisecond },
		SweepInterval: 20 * time.Millisecond,
	}
	type hres struct {
		c   *wss.Conn
		err error
	}
	ch := make(chan hres, 1)
	go func() {
		c, _, err := wss.Hello(ctx, wss.HelloOptions{URL: r.URL(), Code: code, TTL: time.Hour, Options: opts})
		ch <- hres{c, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for r.PendingPairs() == 0 {
		select {
		case hr := <-ch:
			t.Fatalf("hello failed before registering a slot: %v", hr.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("pair slot never registered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cc, _, err := wss.Pair(ctx, wss.PairOptions{URL: r.URL(), Code: code, Options: opts})
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	hr := <-ch
	if hr.err != nil {
		t.Fatalf("hello: %v", hr.err)
	}
	defer cc.Close()
	defer hr.c.Close()
	if cc.SessionID() == "" || cc.SessionID() != hr.c.SessionID() {
		t.Fatalf("session ids differ: %q vs %q", cc.SessionID(), hr.c.SessionID())
	}

	body, err := json.Marshal(map[string]string{"cmd": "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	want := transport.Envelope{Kind: transport.KindCmd, Body: body}
	if err := cc.Send(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := hr.c.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != want.Kind || string(got.Body) != string(want.Body) {
		t.Fatalf("data mismatch: %+v vs %+v", got, want)
	}
}
