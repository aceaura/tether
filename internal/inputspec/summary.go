package inputspec

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/aceaura/tether/internal/proto"
)

// Summary is the confirm-tty description: text content is shown in full because
// the holder is being asked to approve it (design D6).
func Summary(ev []proto.InputEvent) string { return summarize(ev, false) }

// AuditSummary is the audit-log description: text is reduced to a rune count,
// never the content (design D6, requirement 5.2).
func AuditSummary(ev []proto.InputEvent) string { return summarize(ev, true) }

func summarize(ev []proto.InputEvent, redact bool) string {
	parts := make([]string, 0, len(ev))
	for _, e := range ev {
		switch e.Type {
		case "key":
			parts = append(parts, fmt.Sprintf("key %s %s", e.Key, e.Action))
		case "text":
			if redact {
				parts = append(parts, fmt.Sprintf("text <%d runes>", utf8.RuneCountInString(e.Text)))
			} else {
				parts = append(parts, fmt.Sprintf("text %q", e.Text))
			}
		case "mouse_move":
			parts = append(parts, fmt.Sprintf("move %d,%d", e.X, e.Y))
		case "mouse_button":
			parts = append(parts, fmt.Sprintf("mouse %s %s", e.Button, e.Action))
		case "wheel":
			parts = append(parts, fmt.Sprintf("wheel %d,%d", e.DY, e.DX))
		default:
			parts = append(parts, e.Type)
		}
	}
	return fmt.Sprintf("%d events: %s", len(ev), strings.Join(parts, "; "))
}
