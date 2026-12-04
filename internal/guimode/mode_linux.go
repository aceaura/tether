//go:build linux

package guimode

import "os"

// Detect reports shell when neither X11 nor Wayland is reachable via the
// environment; a set DISPLAY/WAYLAND_DISPLAY means a graphical session.
func Detect() string {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return Shell
	}
	return GUI
}
