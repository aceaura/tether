//go:build darwin

package hid

import (
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/inputspec"
)

func TestBuildScriptStrings(t *testing.T) {
	ev, err := inputspec.ParseEvents([]string{"key:ctrl+a", "text:hi\"there", "mouse:move:100,200", "mouse:click:right", "wheel:-3"})
	if err != nil {
		t.Fatal(err)
	}
	s := buildScript(ev)
	for _, want := range []string{
		"ObjC.import('CoreGraphics')",
		"backingScaleFactor",
		"$.CGEventPost(0,",
		"CGEventCreateKeyboardEvent(null, 59, true)",  // ctrl down
		"CGEventCreateKeyboardEvent(null, 0, true)",   // a down (keyCode 0)
		"CGEventCreateKeyboardEvent(null, 0, false)",  // a up
		"CGEventCreateKeyboardEvent(null, 59, false)", // ctrl up
		"flags |= 262144",
		"CGEventKeyboardSetUnicodeString",
		"hi\\\"there",
		"mx = 100 / sf",
		"my = 200 / sf",
		"CGEventCreateMouseEvent(null, 3,", // right down
		"CGEventCreateMouseEvent(null, 4,", // right up
		"CGEventCreateScrollWheelEvent(null, 1, 2, -3, 0)",
		"JSON.stringify({injected: injected})",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("script missing %q:\n%s", want, s)
		}
	}
}
