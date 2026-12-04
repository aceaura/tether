//go:build darwin

package guimode

// Detect always reports gui on macOS: there is no reliable headless signal,
// and the HID/screencap probes already degrade on missing permissions.
func Detect() string { return GUI }
