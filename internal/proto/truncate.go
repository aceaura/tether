package proto

import "fmt"

const (
	// truncMarkerReserve is the byte budget reserved for the truncation
	// marker "\n...[truncated N bytes]...\n" inside a capped string.
	truncMarkerReserve = 48
	// truncHeadPercent is the share of the available budget kept from the
	// head of the output; the remaining 40% keeps the tail, where errors
	// usually are.
	truncHeadPercent = 60
)

// capHeadTail keeps the head (60%) and tail (40%) of s within budget and
// inserts "\n...[truncated N bytes]...\n" between them. Unlike qcs-bridge's
// head-only capString, the tail survives because error messages live there.
func capHeadTail(s string, budget int) (string, bool) {
	if budget < 0 {
		budget = 0
	}
	if len(s) <= budget {
		return s, false
	}
	if budget <= truncMarkerReserve {
		return s[:budget], true
	}
	avail := budget - truncMarkerReserve
	head := avail * truncHeadPercent / 100
	tail := avail - head
	dropped := len(s) - head - tail
	marker := fmt.Sprintf("\n...[truncated %d bytes]...\n", dropped)
	return s[:head] + marker + s[len(s)-tail:], true
}

// Truncate caps stdout/stderr so their combined size stays under
// MaxOutputBytes: stderr gets min(len(stderr), MaxOutputBytes/4), stdout gets
// the rest. It reports whether any truncation happened.
func Truncate(stdout, stderr string) (string, string, bool) {
	stderrBudget := min(len(stderr), MaxOutputBytes/4)
	stdoutBudget := MaxOutputBytes - stderrBudget
	out, t1 := capHeadTail(stdout, stdoutBudget)
	errStr, t2 := capHeadTail(stderr, stderrBudget)
	return out, errStr, t1 || t2
}
