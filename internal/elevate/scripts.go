// Package elevate starts a second agent behind the OS elevation prompt
// (Windows UAC, macOS `osascript … with administrator privileges`, Linux
// `pkexec`).
//
// An elevated child cannot inherit this process' pipes — Windows elevation goes
// through ShellExecute (which refuses handle redirection) and macOS through
// `do shell script` — so the agent is started by a tiny wrapper that redirects
// its merged output into a file and records pid + exit code for the parent.
// Values are pasted into a cmd batch line, a PowerShell script or a /bin/sh
// script, hence the quoting helpers and the guard in firstUnsafe.
package elevate

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// firstUnsafe returns the first value that cannot be embedded verbatim in a
// wrapper script line (a double quote or a line break would end the literal
// early), or "" when everything is safe.
func firstUnsafe(values ...string) string {
	for _, v := range values {
		if strings.ContainsAny(v, "\"\r\n") {
			return v
		}
	}
	return ""
}

// cmdQuote embeds v in a cmd batch line; cmd expands %VAR% even inside quotes,
// and %% is the batch-file escape.
func cmdQuote(v string) string {
	return `"` + strings.ReplaceAll(v, "%", "%%") + `"`
}

// shQuote embeds v in a /bin/sh word; a single-quoted word needs no escaping
// beyond closing, escaping and reopening around each quote.
func shQuote(v string) string {
	return `'` + strings.ReplaceAll(v, `'`, `'\''`) + `'`
}

// psQuote embeds v in a PowerShell single-quoted string: the only escape is a
// doubled quote.
func psQuote(v string) string {
	return `'` + strings.ReplaceAll(v, `'`, `''`) + `'`
}

// runCmd builds the Windows batch wrapper: environment, then the agent with
// stdout and stderr merged into one file so the parent can tail a single
// ordered stream.
func runCmd(binary string, args []string, env map[string]string, logPath string) string {
	var b strings.Builder
	b.WriteString("@echo off\r\n")
	for _, k := range sortedKeys(env) {
		fmt.Fprintf(&b, "set \"%s=%s\"\r\n", k, strings.ReplaceAll(env[k], "%", "%%"))
	}
	b.WriteString(cmdQuote(binary))
	for _, a := range args {
		b.WriteString(" " + cmdQuote(a))
	}
	fmt.Fprintf(&b, " > %s 2>&1\r\n", cmdQuote(logPath))
	return b.String()
}

// launchPs1 runs runCmd inside the elevated context and records pid + exit
// code, which a non-elevated parent cannot query.
func launchPs1(dir string) string {
	// PowerShell only ever reads this on Windows, so the paths are written with
	// backslashes regardless of the host the wrapper was generated on.
	win := func(name string) string {
		return psQuote(strings.ReplaceAll(filepath.Join(dir, name), "/", `\`))
	}
	cmd := win("run.cmd")
	pid := win("pid.txt")
	exit := win("exit.txt")
	return "$ErrorActionPreference = 'Stop'\r\n" +
		"$p = Start-Process -FilePath " + cmd + " -PassThru -WindowStyle Hidden\r\n" +
		"Set-Content -LiteralPath " + pid + " -Value $p.Id\r\n" +
		"$p.WaitForExit()\r\n" +
		"Set-Content -LiteralPath " + exit + " -Value $p.ExitCode\r\n"
}

// runSh is the Unix wrapper: the agent in the background (`nohup` keeps it
// alive when the elevation helper detaches), pid + exit code recorded the same
// way.
func runSh(binary string, args []string, env map[string]string, logPath, dir string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	for _, k := range sortedKeys(env) {
		fmt.Fprintf(&b, "%s=%s\nexport %s\n", k, shQuote(env[k]), k)
	}
	b.WriteString("nohup " + shQuote(binary))
	for _, a := range args {
		b.WriteString(" " + shQuote(a))
	}
	fmt.Fprintf(&b, " > %s 2>&1 &\n", shQuote(logPath))
	b.WriteString("pid=$!\n")
	fmt.Fprintf(&b, "echo \"$pid\" > %s\n", shQuote(filepath.Join(dir, "pid.txt")))
	b.WriteString("wait \"$pid\"\n")
	fmt.Fprintf(&b, "echo \"$?\" > %s\n", shQuote(filepath.Join(dir, "exit.txt")))
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
