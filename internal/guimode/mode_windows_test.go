//go:build windows

package guimode

import "testing"

func TestDetectWindows(t *testing.T) {
	got := Detect()
	if got != GUI && got != Shell {
		t.Fatalf("Detect() = %q, want gui or shell", got)
	}
}
