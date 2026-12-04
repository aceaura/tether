package policy

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/proto"
)

func TestParseModeValid(t *testing.T) {
	for _, s := range []string{"readonly", "confirm", "auto"} {
		m, err := ParseMode(s)
		if err != nil {
			t.Fatalf("ParseMode(%q) unexpected error: %v", s, err)
		}
		if string(m) != s {
			t.Fatalf("ParseMode(%q) = %q, want %q", s, m, s)
		}
	}
}

func TestParseModeInvalid(t *testing.T) {
	_, err := ParseMode("yolo")
	if err == nil {
		t.Fatal("ParseMode(\"yolo\") should fail")
	}
	for _, want := range []string{"readonly", "confirm", "auto"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q must list legal value %q", err, want)
		}
	}
}

func TestReadonlyRejectsWrite(t *testing.T) {
	p, err := New(ModeReadonly, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	d := p.Check(context.Background(), proto.Command{Cmd: "rm -rf /tmp/x"})
	if d.Allow {
		t.Fatal("readonly must reject rm -rf /tmp/x")
	}
	if d.Reason == "" {
		t.Fatal("rejection Reason must be non-empty")
	}
}

func TestReadonlyAllowsRead(t *testing.T) {
	p, err := New(ModeReadonly, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	d := p.Check(context.Background(), proto.Command{Cmd: "kubectl get pods"})
	if !d.Allow {
		t.Fatalf("readonly must allow kubectl get pods, got reason %q", d.Reason)
	}
}

func TestAutoRejectsDangerous(t *testing.T) {
	p, err := New(ModeAuto, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	d := p.Check(context.Background(), proto.Command{Cmd: "rm -rf /"})
	if d.Allow {
		t.Fatal("auto must reject rm -rf /")
	}
	if d.Reason == "" {
		t.Fatal("rejection Reason must be non-empty")
	}
}

func TestAutoAllowsNormal(t *testing.T) {
	p, err := New(ModeAuto, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	d := p.Check(context.Background(), proto.Command{Cmd: "systemctl status nginx"})
	if !d.Allow {
		t.Fatalf("auto must allow systemctl status nginx, got reason %q", d.Reason)
	}
}

func TestConfirmYesAllows(t *testing.T) {
	p, err := New(ModeConfirm, io.Discard, NewFakeTTY("y"))
	if err != nil {
		t.Fatal(err)
	}
	d := p.Check(context.Background(), proto.Command{Cmd: "ls"})
	if !d.Allow {
		t.Fatalf("key y must allow, got reason %q", d.Reason)
	}
}

func TestConfirmNoRejects(t *testing.T) {
	p, err := New(ModeConfirm, io.Discard, NewFakeTTY("n"))
	if err != nil {
		t.Fatal(err)
	}
	d := p.Check(context.Background(), proto.Command{Cmd: "ls"})
	if d.Allow {
		t.Fatal("key n must reject")
	}
	if d.Reason == "" {
		t.Fatal("rejection Reason must be non-empty")
	}
}

func TestConfirmOtherKeyRejects(t *testing.T) {
	p, err := New(ModeConfirm, io.Discard, NewFakeTTY("x"))
	if err != nil {
		t.Fatal(err)
	}
	d := p.Check(context.Background(), proto.Command{Cmd: "ls"})
	if d.Allow {
		t.Fatal("key x must reject")
	}
}

func TestConfirmTimeoutRejects(t *testing.T) {
	// FakeTTY with no keys blocks in ReadKey until ctx is done; a short ctx
	// deadline stands in for the ConfirmTimeout window (the policy takes the
	// earlier of ctx deadline and ConfirmTimeout).
	p, err := New(ModeConfirm, io.Discard, NewFakeTTY(""))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	d := p.Check(ctx, proto.Command{Cmd: "ls"})
	if d.Allow {
		t.Fatal("no key within the confirm window must reject")
	}
	if !strings.Contains(d.Reason, "timed out") {
		t.Fatalf("reason should mention timeout, got %q", d.Reason)
	}
}

func TestConfirmShowsClient(t *testing.T) {
	tty := NewFakeTTY("y")
	p, err := New(ModeConfirm, io.Discard, tty)
	if err != nil {
		t.Fatal(err)
	}
	cmd := proto.Command{Cmd: "echo hello", Client: "kiro"}
	if d := p.Check(context.Background(), cmd); !d.Allow {
		t.Fatalf("expected allow, got reason %q", d.Reason)
	}
	out := tty.(*fakeTTY).output()
	if !strings.Contains(out, "client=kiro") {
		t.Fatalf("prompt must contain client=kiro, got %q", out)
	}
	if !strings.Contains(out, "echo hello") {
		t.Fatalf("prompt must contain the full command, got %q", out)
	}
}

func TestNewConfirmWithoutTTYFails(t *testing.T) {
	p, err := New(ModeConfirm, io.Discard, nil)
	if err == nil {
		t.Fatal("confirm mode without a tty must fail at construction (requirement 7.7)")
	}
	if p != nil {
		t.Fatal("no policy must be returned on error (never a silent downgrade to auto)")
	}
}
