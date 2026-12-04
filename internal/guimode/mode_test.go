package guimode

import "testing"

func TestValid(t *testing.T) {
	for _, m := range []string{GUI, Shell} {
		if !Valid(m) {
			t.Errorf("Valid(%q) = false", m)
		}
	}
	for _, m := range []string{"", "auto", "GUI", "yolo"} {
		if Valid(m) {
			t.Errorf("Valid(%q) = true", m)
		}
	}
}
