package inputspec

import (
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/proto"
)

func TestSummaryRedaction(t *testing.T) {
	ev := []proto.InputEvent{
		{Type: "key", Key: "ctrl", Action: "down"},
		{Type: "text", Text: "secret-password"},
		{Type: "mouse_move", X: 10, Y: 20},
		{Type: "wheel", DY: -3},
	}
	full := Summary(ev)
	audit := AuditSummary(ev)
	if !strings.Contains(full, "secret-password") {
		t.Fatalf("confirm summary must show text: %q", full)
	}
	if strings.Contains(audit, "secret-password") {
		t.Fatalf("audit summary must not contain text: %q", audit)
	}
	if !strings.Contains(audit, "text <15 runes>") {
		t.Fatalf("audit summary must carry rune count: %q", audit)
	}
	for _, want := range []string{"4 events:", "key ctrl down", "move 10,20", "wheel -3,0"} {
		if !strings.Contains(audit, want) {
			t.Fatalf("audit summary missing %q: %q", want, audit)
		}
	}
}
