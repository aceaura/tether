package shell

import (
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/aceaura/tether/internal/caps"
)

// Build returns the exact argv for running cmd in shell s, following the
// fixed 8-row table of design §6.2. An unknown family is an error, never
// an empty argv.
func Build(s caps.Shell, cmd string) ([]string, error) {
	// wsl:<distro> is keyed by Name (its Family is posix, so the name
	// check must come first).
	if distro, ok := strings.CutPrefix(s.Name, "wsl:"); ok {
		if distro == "" {
			return nil, fmt.Errorf("shell: empty wsl distro in name %q", s.Name)
		}
		return []string{"wsl.exe", "-d", distro, "--", "bash", "-c", cmd}, nil
	}
	switch s.Family {
	case caps.FamilyPOSIX, caps.FamilyFish, caps.FamilyCsh, caps.FamilyNu:
		return []string{s.Path, "-c", cmd}, nil
	case caps.FamilyBusybox:
		return []string{s.Path, "sh", "-c", cmd}, nil
	case caps.FamilyPowerShell:
		// -EncodedCommand, not -Command: with -Command, quotes, $ and
		// newlines get double-escaped by PowerShell's argument parsing
		// and CreateProcess command-line joining, which is unreliable in
		// practice. UTF-16LE + base64 turns the whole script into a
		// single token that needs no escaping (design §6.2).
		return []string{
			s.Path,
			"-NoProfile", "-NonInteractive",
			"-ExecutionPolicy", "Bypass",
			"-OutputFormat", "Text",
			"-EncodedCommand", encodePowerShell(psPreamble() + "\n" + cmd),
		}, nil
	case caps.FamilyCmd:
		return []string{s.Path, "/d", "/s", "/c", cmd}, nil
	default:
		return nil, fmt.Errorf("shell: unknown family %q for shell %q", s.Family, s.Name)
	}
}

// encodePowerShell converts a script to UTF-16LE and then base64, the
// format expected by PowerShell's -EncodedCommand.
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	b := make([]byte, 0, len(units)*2)
	for _, u := range units {
		b = append(b, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// psPreamble is the fixed prologue forcing UTF-8 output and silencing the
// progress bar (design §6.2). The encoding setters are wrapped in
// try/catch: with stdout redirected there may be no console handle and
// the setter can throw — that must not fail the whole command; output
// then degrades to codepage transcoding (§6.5).
func psPreamble() string {
	return `$ErrorActionPreference='Continue'
$ProgressPreference='SilentlyContinue'
try {
  [Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false)
  $OutputEncoding=[Console]::OutputEncoding
} catch {}`
}
