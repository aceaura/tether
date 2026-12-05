//go:build windows

package elevate

import (
	"os/exec"
	"path/filepath"
	"strconv"
)

// launchCommand asks ShellExecute for elevation: the UAC prompt is shown to the
// holder, and the elevated PowerShell runs launch.ps1 (handle redirection is
// refused across the elevation boundary, hence the file-based wrapper).
func launchCommand(dir string) *exec.Cmd {
	ps1 := psQuote(filepath.Join(dir, "launch.ps1"))
	return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"Start-Process -Verb RunAs -FilePath 'powershell.exe' "+
			"-ArgumentList '-NoProfile','-ExecutionPolicy','Bypass','-File',"+ps1)
}

// killCommand terminates the elevated agent — a second UAC prompt.
func killCommand(pid int) *exec.Cmd {
	return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"Start-Process -Verb RunAs -FilePath 'taskkill.exe' "+
			"-ArgumentList '/PID','"+strconv.Itoa(pid)+"','/T','/F' -WindowStyle Hidden")
}
