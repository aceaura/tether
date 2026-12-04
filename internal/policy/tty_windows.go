//go:build windows

package policy

import "os"

// OpenTTY opens the Windows console: CONIN$ for key input and CONOUT$ for
// prompts. It fails when the process has no console (e.g. redirected or
// service startup), which must abort confirm-mode startup (requirement 7.7).
func OpenTTY() (TTY, error) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	return newConsoleTTY(in, out), nil
}
