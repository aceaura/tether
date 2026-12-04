package inputspec

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/aceaura/tether/internal/proto"
)

// ParseEvents expands one token per argv element into atomic events. Composite
// tokens (key combos, click, dblclick) are expanded here so Validate and the
// backends only ever see atomic down/up/move/text/wheel events.
func ParseEvents(argv []string) ([]proto.InputEvent, error) {
	var ev []proto.InputEvent
	for _, tok := range argv {
		more, err := parseToken(tok)
		if err != nil {
			return nil, err
		}
		ev = append(ev, more...)
	}
	return ev, nil
}

func parseToken(tok string) ([]proto.InputEvent, error) {
	kind, rest, ok := strings.Cut(tok, ":")
	if !ok {
		return nil, fmt.Errorf("input_invalid: token %q missing ':'", tok)
	}
	switch kind {
	case "key":
		modsList, key, err := ParseKeyCombo(rest)
		if err != nil {
			return nil, err
		}
		var ev []proto.InputEvent
		for _, m := range modsList {
			ev = append(ev, proto.InputEvent{Type: "key", Key: m, Action: "down"})
		}
		ev = append(ev,
			proto.InputEvent{Type: "key", Key: key, Action: "down"},
			proto.InputEvent{Type: "key", Key: key, Action: "up"})
		for i := len(modsList) - 1; i >= 0; i-- {
			ev = append(ev, proto.InputEvent{Type: "key", Key: modsList[i], Action: "up"})
		}
		return ev, nil
	case "text":
		if rest == "" {
			return nil, fmt.Errorf("input_invalid: empty text token")
		}
		return []proto.InputEvent{{Type: "text", Text: rest}}, nil
	case "mouse":
		action, arg, ok := strings.Cut(rest, ":")
		if !ok {
			return nil, fmt.Errorf("input_invalid: mouse token %q", tok)
		}
		if action == "move" {
			xs, ys, ok := strings.Cut(arg, ",")
			if !ok {
				return nil, fmt.Errorf("input_invalid: mouse move needs X,Y: %q", tok)
			}
			x, err := strconv.Atoi(xs)
			if err != nil {
				return nil, fmt.Errorf("input_invalid: bad X %q", xs)
			}
			y, err := strconv.Atoi(ys)
			if err != nil {
				return nil, fmt.Errorf("input_invalid: bad Y %q", ys)
			}
			return []proto.InputEvent{{Type: "mouse_move", X: x, Y: y}}, nil
		}
		switch arg {
		case "left", "right", "middle":
		default:
			return nil, fmt.Errorf("input_invalid: unknown button %q", arg)
		}
		click := []proto.InputEvent{
			{Type: "mouse_button", Button: arg, Action: "down"},
			{Type: "mouse_button", Button: arg, Action: "up"},
		}
		switch action {
		case "down", "up":
			return []proto.InputEvent{{Type: "mouse_button", Button: arg, Action: action}}, nil
		case "click":
			return click, nil
		case "dblclick":
			return append(append([]proto.InputEvent{}, click...), click...), nil
		default:
			return nil, fmt.Errorf("input_invalid: unknown mouse action %q", action)
		}
	case "wheel":
		dys, dxs, hasDX := strings.Cut(rest, ",")
		dy, err := strconv.Atoi(dys)
		if err != nil {
			return nil, fmt.Errorf("input_invalid: bad wheel DY %q", dys)
		}
		dx := 0
		if hasDX {
			dx, err = strconv.Atoi(dxs)
			if err != nil {
				return nil, fmt.Errorf("input_invalid: bad wheel DX %q", dxs)
			}
		}
		return []proto.InputEvent{{Type: "wheel", DY: dy, DX: dx}}, nil
	default:
		return nil, fmt.Errorf("input_invalid: unknown token kind %q", kind)
	}
}
