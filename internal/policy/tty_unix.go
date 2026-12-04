//go:build !windows

package policy

import "os"

// OpenTTY opens the controlling terminal /dev/tty for both reading keys and
// writing prompts. It fails when no controlling terminal exists (e.g. the
// agent runs detached), which must abort confirm-mode startup (requirement 7.7).
func OpenTTY() (TTY, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return newConsoleTTY(f, f), nil
}
