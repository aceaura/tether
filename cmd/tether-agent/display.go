package main

import (
	"fmt"
	"strings"

	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/term"
)

// ShowResult prints the full interaction to the agent terminal so the remote
// operator sees every command and its output. Blocks are indented two spaces
// so wrapped output stays visually inside its section.
func ShowResult(c proto.Command, r proto.Result) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<<< RESULT id=%s client=%s shell=%s exit=%d truncated=%v\n",
		r.ID, orDash(c.Client), orDash(r.Shell), r.ExitCode, r.Truncated)
	if r.Rejected != "" {
		fmt.Fprintf(&sb, "  [REJECTED] %s\n", r.Rejected)
	}
	sb.WriteString("  ----- stdout -----\n")
	writeBlock(&sb, r.Stdout)
	sb.WriteString("  ----- stderr -----\n")
	writeBlock(&sb, r.Stderr)
	if r.FullOutput != "" {
		fmt.Fprintf(&sb, "  full output: %s\n", r.FullOutput)
	}
	sb.WriteString("  ------------------\n")
	term.Println(sb.String())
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

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
