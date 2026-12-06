package main

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/proto"
)

// FormatResult renders a result in the qcs-bridge three-section form:
// [REJECTED] / stdout / [stderr] / [exit_code=N] (design §11, requirement 6.5).
func FormatResult(r proto.Result) string {
	var sb strings.Builder
	if r.Rejected != "" {
		fmt.Fprintf(&sb, "[REJECTED] %s\n", r.Rejected)
	}
	if r.Stdout != "" {
		sb.WriteString(r.Stdout)
		if !strings.HasSuffix(r.Stdout, "\n") {
			sb.WriteString("\n")
		}
	}
	if r.Stderr != "" {
		fmt.Fprintf(&sb, "[stderr]\n%s\n", r.Stderr)
	}
	if r.TimedOut {
		sb.WriteString("[note] command timed out and its process tree was killed\n")
	}
	if r.Truncated {
		sb.WriteString("[note] output was truncated to fit the transfer limit")
		if r.FullOutput != "" {
			fmt.Fprintf(&sb, "; full output on remote: %s", r.FullOutput)
		}
		sb.WriteString("\n")
	}
	fmt.Fprintf(&sb, "[exit_code=%d]", r.ExitCode)
	return sb.String()
}

// FormatSessions renders the ls table with stable columns for harness parsing
// (requirement 11A.10). The MODE column reports the session mode reported by
// the remote agent (multi-session-desktop requirement 3.7/5.2): a long-lived
// session has no expiry, so TTL_LEFT reads 长期 instead of a countdown.
func FormatSessions(ss []daemon.SessionInfo) string {
	var sb strings.Builder
	tw := tabwriter.NewWriter(&sb, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSID\tOS/ARCH\tSTATE\tMODE\tTTL_LEFT\tQUEUE")
	for _, s := range ss {
		handle := s.SID
		if len(handle) > daemon.HandleLen {
			handle = handle[:daemon.HandleLen]
		}
		mode, ttl := "short", fmt.Sprintf("%ds", s.TTLLeftS)
		if s.Long {
			mode, ttl = "long", "长期"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s/%s\t%s\t%s\t%s\t%d",
			s.Name, handle, s.OS, s.Arch, s.State, mode, ttl, s.QueueDepth)
		if s.HeldBy != "" {
			// Held sessions get a trailing held-by=<client> cell (design §9.7).
			fmt.Fprintf(tw, "\theld-by=%s", s.HeldBy)
		}
		if s.Invalid {
			// A session whose relay record is gone stays listed with its
			// reason (multi-session-desktop requirement 5.3).
			fmt.Fprintf(tw, "\tinvalid=%s", s.InvalidReason)
		}
		fmt.Fprintln(tw)
	}
	tw.Flush()
	return sb.String()
}

// sessionModeText renders the session mode reported by the remote agent
// (multi-session-desktop requirement 3.7).
func sessionModeText(long bool) string {
	if long {
		return "长期 (long: no TTL / idle expiry)"
	}
	return "临时 (short: ttl + idle expiry)"
}

// ttlText renders the remaining lifetime. A long-lived session has no
// deadline: the wire value is 0 / -1 and the human form says so instead of
// printing a misleading countdown.
func ttlText(long bool, ttlLeftS int64) string {
	if long {
		return "长期 (no expiry)"
	}
	return fmt.Sprintf("%ds", ttlLeftS)
}

// FormatCapsShellTable renders only the shell table (used by info --shells).
func FormatCapsShellTable(c caps.Capabilities) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "shell_default: %s  shell_recommended: %s\n", c.ShellDefault, c.ShellRecommended)
	tw := tabwriter.NewWriter(&sb, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tFAMILY\tVERSION\tDEFAULT\tRECOMMENDED")
	for _, sh := range c.Shells {
		ver := sh.Version
		if ver == "" {
			ver = fmt.Sprintf("%d.%d", sh.Major, sh.Minor)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%t\n", sh.Name, sh.Family, ver, sh.Default, sh.Recommended)
	}
	tw.Flush()
	return sb.String()
}

// FormatCaps renders the capabilities manifest in human-readable form, with a
// shell table carrying family/version/recommended (design §11). The session
// mode line reports the agent-reported long/short mode (requirement 3.7).
func FormatCaps(c caps.Capabilities) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "os:        %s/%s (%s)\n", c.OS, c.Arch, c.OSVersion)
	fmt.Fprintf(&sb, "user:      %s@%s (elevated=%t)\n", c.User, c.Hostname, c.Elevated)
	fmt.Fprintf(&sb, "mode:      %s\n", c.Mode)
	fmt.Fprintf(&sb, "session:   %s\n", sessionModeText(c.Long))
	fmt.Fprintf(&sb, "cwd:       %s\n", c.Cwd)
	fmt.Fprintf(&sb, "home:      %s\n", c.HomeDir)
	fmt.Fprintf(&sb, "ttl_left:  %s\n", ttlText(c.Long, c.TTLLeftS))
	fmt.Fprintf(&sb, "agent:     %s\n", c.AgentVersion)
	if c.Codepage != 0 {
		fmt.Fprintf(&sb, "codepage:  %d\n", c.Codepage)
	}
	fmt.Fprintf(&sb, "shell_default:     %s\n", c.ShellDefault)
	fmt.Fprintf(&sb, "shell_recommended: %s\n", c.ShellRecommended)
	if len(c.Shells) > 0 {
		sb.WriteString("\nshells:\n")
		tw := tabwriter.NewWriter(&sb, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  NAME\tFAMILY\tVERSION\tDEFAULT\tRECOMMENDED")
		for _, sh := range c.Shells {
			ver := sh.Version
			if ver == "" {
				ver = fmt.Sprintf("%d.%d", sh.Major, sh.Minor)
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%t\t%t\n", sh.Name, sh.Family, ver, sh.Default, sh.Recommended)
		}
		tw.Flush()
	}
	if len(c.Tools) > 0 {
		sb.WriteString("\ntools:\n")
		for _, t := range c.Tools {
			fmt.Fprintf(&sb, "  %s %s\n", t.Name, t.Version)
		}
	}
	for _, w := range c.ProbeWarnings {
		fmt.Fprintf(&sb, "[probe warning] %s\n", w)
	}
	return sb.String()
}
