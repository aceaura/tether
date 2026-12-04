//go:build !windows

package caps

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// osVersion reads /etc/os-release PRETTY_NAME on Linux and runs
// sw_vers -productVersion on darwin (design §5.2).
func osVersion(ctx context.Context) string {
	switch runtime.GOOS {
	case "linux":
		b, err := os.ReadFile("/etc/os-release")
		if err != nil {
			return ""
		}
		for _, ln := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(ln, "PRETTY_NAME="); ok {
				return strings.Trim(strings.TrimSpace(v), `"`)
			}
		}
		return ""
	case "darwin":
		ctx, cancel := context.WithTimeout(ctx, ProbeItemTimeout)
		defer cancel()
		out, err := exec.CommandContext(ctx, "sw_vers", "-productVersion").Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	return ""
}

// isElevated reports whether the process runs as root.
func isElevated() bool { return os.Geteuid() == 0 }

// consoleCodepage is always 0 on Unix (no console codepage concept).
func consoleCodepage() int { return 0 }
