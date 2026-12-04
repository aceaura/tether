//go:build !windows && !linux && !darwin

package guimode

// Detect reports shell on platforms without a GUI backend.
func Detect() string { return Shell }
