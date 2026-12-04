package inputspec

import (
	"reflect"
	"testing"

	"github.com/aceaura/tether/internal/proto"
)

func TestParseTokens(t *testing.T) {
	cases := []struct {
		tok  string
		want []proto.InputEvent
	}{
		{"key:esc", []proto.InputEvent{{Type: "key", Key: "esc", Action: "down"}, {Type: "key", Key: "esc", Action: "up"}}},
		{"key:ctrl+shift+esc", []proto.InputEvent{
			{Type: "key", Key: "ctrl", Action: "down"},
			{Type: "key", Key: "shift", Action: "down"},
			{Type: "key", Key: "esc", Action: "down"},
			{Type: "key", Key: "esc", Action: "up"},
			{Type: "key", Key: "shift", Action: "up"},
			{Type: "key", Key: "ctrl", Action: "up"},
		}},
		{"text:hello world", []proto.InputEvent{{Type: "text", Text: "hello world"}}},
		{"mouse:move:-100,200", []proto.InputEvent{{Type: "mouse_move", X: -100, Y: 200}}},
		{"mouse:click:left", []proto.InputEvent{
			{Type: "mouse_button", Button: "left", Action: "down"},
			{Type: "mouse_button", Button: "left", Action: "up"},
		}},
		{"mouse:dblclick:right", []proto.InputEvent{
			{Type: "mouse_button", Button: "right", Action: "down"},
			{Type: "mouse_button", Button: "right", Action: "up"},
			{Type: "mouse_button", Button: "right", Action: "down"},
			{Type: "mouse_button", Button: "right", Action: "up"},
		}},
		{"mouse:down:middle", []proto.InputEvent{{Type: "mouse_button", Button: "middle", Action: "down"}}},
		{"wheel:-3", []proto.InputEvent{{Type: "wheel", DY: -3}}},
		{"wheel:0,2", []proto.InputEvent{{Type: "wheel", DX: 2}}},
	}
	for _, tc := range cases {
		got, err := ParseEvents([]string{tc.tok})
		if err != nil {
			t.Fatalf("%s: %v", tc.tok, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %+v want %+v", tc.tok, got, tc.want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, tok := range []string{
		"esc", "key:", "key:bogus", "key:bogus+esc", "text:", "mouse:move:1",
		"mouse:move:a,b", "mouse:click:thumb", "mouse:drag:left", "wheel:x",
		"wheel:1,x", "bogus:1",
	} {
		if _, err := ParseEvents([]string{tok}); err == nil {
			t.Fatalf("token %q must fail", tok)
		}
	}
}

func TestParseMultiOrder(t *testing.T) {
	ev, err := ParseEvents([]string{"mouse:move:1,2", "key:a", "wheel:1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ev) != 4 || ev[0].Type != "mouse_move" || ev[3].Type != "wheel" {
		t.Fatalf("order broken: %+v", ev)
	}
}
