// Package guimode detects whether the agent runs inside a graphical session
// (gui: keyboard/mouse injection + screen capture available) or a pure
// console session (shell: exec only). The result feeds caps.Options.Mode and
// is reported to the CLI as Capabilities.Mode after pairing.
package guimode

const (
	GUI   = "gui"
	Shell = "shell"
)

// Valid reports whether m is an accepted explicit -mode value.
func Valid(m string) bool { return m == GUI || m == Shell }
