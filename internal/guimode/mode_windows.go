//go:build windows

package guimode

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procProcessIdToSessionId = windows.NewLazySystemDLL("kernel32.dll").NewProc("ProcessIdToSessionId")

// Detect reports shell for session 0 (services, headless SSH) and gui for
// interactive sessions. On API failure it falls back to gui so the real
// backend probes make the final capability call.
func Detect() string {
	var sid uint32
	r, _, _ := procProcessIdToSessionId.Call(
		uintptr(windows.GetCurrentProcessId()),
		uintptr(unsafe.Pointer(&sid)),
	)
	if r != 0 && sid == 0 {
		return Shell
	}
	return GUI
}
