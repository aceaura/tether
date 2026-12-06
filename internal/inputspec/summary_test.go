package inputspec

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/proto"
)

func TestAuditSummaryKeepsNonTextEvents(t *testing.T) {
	ev := []proto.InputEvent{
		{Type: "key", Key: "ctrl", Action: "down"},
		{Type: "mouse_move", X: 10, Y: 20},
		{Type: "wheel", DY: -3},
	}
	audit := AuditSummary(ev)
	for _, want := range []string{"3 events:", "key ctrl down", "move 10,20", "wheel -3,0"} {
		if !strings.Contains(audit, want) {
			t.Fatalf("audit summary missing %q: %q", want, audit)
		}
	}
}

func TestAuditSummaryTextShort(t *testing.T) {
	audit := AuditSummary([]proto.InputEvent{{Type: "text", Text: "secret-password"}})
	if want := `text "secret-password"`; !strings.Contains(audit, want) {
		t.Fatalf("audit summary missing %q: %q", want, audit)
	}
	if strings.Contains(audit, "字符") {
		t.Fatalf("short text must not report omitted characters: %q", audit)
	}
}

func TestAuditSummaryTextCapsAtPreviewRunes(t *testing.T) {
	long := strings.Repeat("a", TextPreviewRunes+5)
	audit := AuditSummary([]proto.InputEvent{{Type: "text", Text: long}})
	want := fmt.Sprintf("text %q +5 字符", strings.Repeat("a", TextPreviewRunes))
	if !strings.Contains(audit, want) {
		t.Fatalf("audit summary missing %q: %q", want, audit)
	}
	if strings.Contains(audit, long) {
		t.Fatalf("audit summary must not carry the full text: %q", audit)
	}
}

func TestAuditSummaryTextFirstLineOnly(t *testing.T) {
	audit := AuditSummary([]proto.InputEvent{{Type: "text", Text: "first line\nsecond line"}})
	if want := `text "first line" +12 字符`; !strings.Contains(audit, want) {
		t.Fatalf("audit summary missing %q: %q", want, audit)
	}
	if strings.Contains(audit, "second line") {
		t.Fatalf("audit summary must drop lines past the first: %q", audit)
	}
}
