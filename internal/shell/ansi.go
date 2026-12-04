package shell

import (
	"regexp"
	"strings"
)

// The four escape-sequence patterns of design §6.6, applied in this
// order: CSI first, then OSC (whose ESC ] terminator would otherwise be
// eaten by the two-byte pattern), then two-byte escapes, then charset
// selection.
var (
	csiRe     = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	oscRe     = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	twoByteRe = regexp.MustCompile(`\x1b[@-Z\\-_]`)
	charsetRe = regexp.MustCompile(`\x1b[()][0-9A-Za-z]`)
)

// Strip removes CSI / OSC / two-byte escapes and charset selection
// sequences from s.
func Strip(s string) string {
	s = csiRe.ReplaceAllString(s, "")
	s = oscRe.ReplaceAllString(s, "")
	s = twoByteRe.ReplaceAllString(s, "")
	s = charsetRe.ReplaceAllString(s, "")
	return s
}

// NormalizeNewlines turns \r\n into \n and any remaining lone \r into \n.
func NormalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}
