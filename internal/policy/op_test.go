package policy

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestCheckOpMatrix(t *testing.T) {
	cases := []struct {
		mode  Mode
		kind  string
		allow bool
	}{
		{ModeReadonly, "input", false},
		{ModeReadonly, "screen", true},
		{ModeAuto, "input", true},
		{ModeAuto, "screen", true},
	}
	for _, tc := range cases {
		p, err := New(tc.mode, io.Discard, nil)
		if err != nil {
			t.Fatal(err)
		}
		d := p.CheckOp(context.Background(), Op{Kind: tc.kind, Summary: "s"})
		if d.Allow != tc.allow {
			t.Fatalf("%s/%s: allow=%v reason=%q, want allow=%v", tc.mode, tc.kind, d.Allow, d.Reason, tc.allow)
		}
		if !tc.allow && d.Reason != "policy_readonly" {
			t.Fatalf("%s/%s: reason %q, want policy_readonly", tc.mode, tc.kind, d.Reason)
		}
	}
}

func TestConfirmOpYesShowsSummary(t *testing.T) {
	tty := NewFakeTTY("y")
	p, err := New(ModeConfirm, io.Discard, tty)
	if err != nil {
		t.Fatal(err)
	}
	d := p.CheckOp(context.Background(), Op{Kind: "input", Summary: "3 events: key ctrl+c; text <5 runes>"})
	if !d.Allow {
		t.Fatalf("key y must allow, got reason %q", d.Reason)
	}
	if out := tty.(*fakeTTY).output(); !strings.Contains(out, "3 events") {
		t.Fatalf("prompt must contain the op summary, got %q", out)
	}
}

func TestConfirmOpNoRejects(t *testing.T) {
	p, err := New(ModeConfirm, io.Discard, NewFakeTTY("n"))
	if err != nil {
		t.Fatal(err)
	}
	if d := p.CheckOp(context.Background(), Op{Kind: "screen", Summary: "screen monitor 0"}); d.Allow {
		t.Fatal("key n must reject")
	}
}

func TestConfirmOpTimeoutRejects(t *testing.T) {
	p, err := New(ModeConfirm, io.Discard, NewFakeTTY(""))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	d := p.CheckOp(ctx, Op{Kind: "input", Summary: "s"})
	if d.Allow || !strings.Contains(d.Reason, "timed out") {
		t.Fatalf("no key within window must reject with timeout, got %+v", d)
	}
}
