package inputspec

import (
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/proto"
)

func TestValidateRejects(t *testing.T) {
	vr := Rect{X: -100, Y: 0, W: 2000, H: 1000}
	cases := []struct {
		name string
		ev   []proto.InputEvent
		want string
	}{
		{"unknown key", []proto.InputEvent{{Type: "key", Key: "bogus", Action: "down"}}, "unknown key"},
		{"bad action", []proto.InputEvent{{Type: "key", Key: "a", Action: "press"}}, "bad key action"},
		{"mods on atomic", []proto.InputEvent{{Type: "key", Key: "a", Action: "down", Mods: []string{"ctrl"}}}, "must not carry mods"},
		{"empty text", []proto.InputEvent{{Type: "text"}}, "empty text"},
		{"coord out", []proto.InputEvent{{Type: "mouse_move", X: 1900, Y: 0}}, "outside virtual screen"},
		{"coord neg out", []proto.InputEvent{{Type: "mouse_move", X: -101, Y: 0}}, "outside virtual screen"},
		{"bad button", []proto.InputEvent{{Type: "mouse_button", Button: "thumb", Action: "down"}}, "unknown button"},
		{"bad button action", []proto.InputEvent{{Type: "mouse_button", Button: "left", Action: "click"}}, "bad button action"},
		{"zero wheel", []proto.InputEvent{{Type: "wheel"}}, "zero wheel"},
		{"wheel too big", []proto.InputEvent{{Type: "wheel", DY: 121}}, "exceeds"},
		{"wheel dx too big", []proto.InputEvent{{Type: "wheel", DX: -121}}, "exceeds"},
		{"unknown type", []proto.InputEvent{{Type: "tap"}}, "unknown event type"},
	}
	for _, tc := range cases {
		err := Validate(tc.ev, vr)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err=%v want contains %q", tc.name, err, tc.want)
		}
	}
	tooMany := make([]proto.InputEvent, proto.MaxInputEvents+1)
	for i := range tooMany {
		tooMany[i] = proto.InputEvent{Type: "key", Key: "a", Action: "down"}
	}
	if err := Validate(tooMany, vr); err == nil || !strings.Contains(err.Error(), "input_too_large") {
		t.Fatalf("event count cap: %v", err)
	}
	long := []proto.InputEvent{{Type: "text", Text: strings.Repeat("x", proto.MaxInputTextRunes+1)}}
	if err := Validate(long, vr); err == nil || !strings.Contains(err.Error(), "input_too_large") {
		t.Fatalf("rune cap: %v", err)
	}
}

func TestValidateAccepts(t *testing.T) {
	vr := Rect{X: -100, Y: -50, W: 2000, H: 1000}
	ev := []proto.InputEvent{
		{Type: "mouse_move", X: -100, Y: -50},
		{Type: "mouse_move", X: 1899, Y: 949},
		{Type: "key", Key: "ctrl", Action: "down"},
		{Type: "text", Text: "héllo 世界"},
		{Type: "wheel", DY: -120, DX: 120},
	}
	if err := Validate(ev, vr); err != nil {
		t.Fatalf("valid batch rejected: %v", err)
	}
	if err := Validate([]proto.InputEvent{{Type: "mouse_move", X: 99999, Y: 99999}}, Rect{}); err != nil {
		t.Fatalf("unknown bounds must skip coord check: %v", err)
	}
}

func TestUnionRect(t *testing.T) {
	got := UnionRect([]Rect{{X: -100, Y: 0, W: 100, H: 100}, {X: 0, Y: -50, W: 200, H: 150}})
	want := Rect{X: -100, Y: -50, W: 300, H: 150}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if UnionRect(nil) != (Rect{}) {
		t.Fatal("empty union must be zero")
	}
}
