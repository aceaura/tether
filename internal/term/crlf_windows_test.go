//go:build windows

package term

import (
	"bytes"
	"testing"
)

func TestCRLFWriter(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	in := "a\nb\r\nc\n"
	n, err := w.Write([]byte(in))
	if err != nil || n != len(in) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if got := buf.String(); got != "a\r\nb\r\nc\r\n" {
		t.Fatalf("got %q, want %q", got, "a\r\nb\r\nc\r\n")
	}
}
