// Package resultblock renders a command result's stdout/stderr in the block
// grammar both ends of a session share: the agent prints it to its terminal,
// the daemon writes it into the controller-side audit log, and the desktop log
// view parses the same shape on either side.
package resultblock

import "strings"

// Terminator closes a result block; body lines are indented two spaces so
// wrapped output stays visually inside its section.
const Terminator = "  ------------------"

// Sections renders the stdout and stderr sections, each line indented two
// spaces, including the trailing newline of the last body line.
func Sections(stdout, stderr string) string {
	var sb strings.Builder
	sb.WriteString("  ----- stdout -----\n")
	writeBlock(&sb, stdout)
	sb.WriteString("  ----- stderr -----\n")
	writeBlock(&sb, stderr)
	return sb.String()
}

func writeBlock(sb *strings.Builder, s string) {
	if s == "" {
		sb.WriteString("  (empty)\n")
		return
	}
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		sb.WriteString("  " + line + "\n")
	}
}
