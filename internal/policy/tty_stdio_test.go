package policy

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestStdioTTYKeys(t *testing.T) {
	tty := NewStdioTTY(strings.NewReader("y\nn\n\nyes\n"), io.Discard)
	defer tty.Close()
	ctx := context.Background()
	for _, want := range []rune{'y', 'n', 0, 'y'} {
		got, err := tty.ReadKey(ctx)
		if err != nil || got != want {
			t.Fatalf("ReadKey = %q, %v; want %q", got, err, want)
		}
	}
}

func TestStdioTTYEOFRejects(t *testing.T) {
	tty := NewStdioTTY(strings.NewReader(""), io.Discard)
	defer tty.Close()
	if _, err := tty.ReadKey(context.Background()); err != io.EOF {
		t.Fatalf("ReadKey at EOF = %v; want io.EOF", err)
	}
}

func TestStdioTTYTimeout(t *testing.T) {
	pr, _ := io.Pipe() // no writer: reads block until ctx expires
	tty := NewStdioTTY(pr, io.Discard)
	defer tty.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := tty.ReadKey(ctx); err != context.DeadlineExceeded {
		t.Fatalf("ReadKey = %v; want DeadlineExceeded", err)
	}
}

func TestStdioTTYCloseUnblocks(t *testing.T) {
	pr, pw := io.Pipe()
	tty := NewStdioTTY(pr, io.Discard)
	done := make(chan error, 1)
	go func() {
		_, err := tty.ReadKey(context.Background())
		done <- err
	}()
	tty.Close()
	_ = pw.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ReadKey still blocked after Close")
	}
}

func TestStdioTTYWrite(t *testing.T) {
	var buf bytes.Buffer
	tty := NewStdioTTY(strings.NewReader(""), &buf)
	defer tty.Close()
	if _, err := tty.Write([]byte("allow? [y/N] ")); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "allow? [y/N] " {
		t.Fatalf("Write output = %q", buf.String())
	}
}
