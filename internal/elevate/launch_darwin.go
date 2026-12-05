//go:build darwin

package elevate

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// launchCommand runs the wrapper through `do shell script … with administrator
// privileges`; the holder types the password in the system dialog.
func launchCommand(dir string) *exec.Cmd {
	sh := strings.ReplaceAll(filepath.Join(dir, "run.sh"), `\`, `\\`)
	return exec.Command("osascript", "-e",
		`do shell script ("sh " & quoted form of "`+sh+`") with administrator privileges`)
}

// killCommand terminates the elevated agent — a second authorization prompt.
func killCommand(pid int) *exec.Cmd {
	return exec.Command("osascript", "-e",
		`do shell script "kill `+strconv.Itoa(pid)+`" with administrator privileges`)
}
