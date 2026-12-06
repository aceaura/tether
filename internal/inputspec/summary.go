package inputspec

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/aceaura/tether/internal/proto"
)

// TextPreviewRunes caps how much of a text event's first line reaches the
// audit log; everything past it is reported as a character count.
const TextPreviewRunes = 1024

// AuditSummary is the audit-log description: text is reduced to its first line
// capped at TextPreviewRunes, plus a character count for the rest (design D6).
func AuditSummary(ev []proto.InputEvent) string { return summarize(ev) }

func summarize(ev []proto.InputEvent) string {
	parts := make([]string, 0, len(ev))
	for _, e := range ev {
		switch e.Type {
		case "key":
			parts = append(parts, fmt.Sprintf("key %s %s", e.Key, e.Action))
		case "text":
			parts = append(parts, auditText(e.Text))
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

func auditText(s string) string {
	first := s
	if i := strings.IndexAny(first, "\r\n"); i >= 0 {
		first = first[:i]
	}
	shown := []rune(first)
	if len(shown) > TextPreviewRunes {
		shown = shown[:TextPreviewRunes]
	}
	if omitted := utf8.RuneCountInString(s) - len(shown); omitted > 0 {
		return fmt.Sprintf("text %q +%d 字符", string(shown), omitted)
	}
	return fmt.Sprintf("text %q", string(shown))
}
