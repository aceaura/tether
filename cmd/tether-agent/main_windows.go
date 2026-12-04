//go:build windows

package main

import (
	"golang.org/x/sys/windows"

	"github.com/aceaura/tether/internal/term"
)

// init sets per-monitor DPI awareness v2 so monitor rects and BitBlt captures
// are in physical pixels (requirement 7.2). Failure is a warning, not an abort.
func init() {
	const perMonitorAwareV2 = ^uintptr(3) // -4
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("SetProcessDpiAwarenessContext")
	if r, _, _ := proc.Call(perMonitorAwareV2); r == 0 {
		term.Errln("warning: SetProcessDpiAwarenessContext failed; monitor rects may be DPI-scaled")
	}
}
