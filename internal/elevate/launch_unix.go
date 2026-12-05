//go:build !windows && !darwin

package elevate

import (
	"os/exec"
	"path/filepath"
	"strconv"
)

// launchCommand runs the wrapper through pkexec, which shows the desktop
// authorization dialog. Without pkexec the holder can run the generated script
// by hand: `sudo sh <dir>/run.sh`.
func launchCommand(dir string) *exec.Cmd {
	return exec.Command("pkexec", "sh", filepath.Join(dir, "run.sh"))
}

// killCommand terminates the elevated agent — a second authorization prompt.
func killCommand(pid int) *exec.Cmd {
	return exec.Command("pkexec", "kill", strconv.Itoa(pid))
}
