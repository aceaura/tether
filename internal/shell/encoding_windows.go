//go:build windows

package shell

import "golang.org/x/sys/windows"

// currentCodepage returns the console output codepage, falling back to
// the ANSI codepage when there is no console (service/redirected launch).
func currentCodepage() int {
	if cp, err := windows.GetConsoleOutputCP(); err == nil && cp != 0 {
		return int(cp)
	}
	return int(windows.GetACP())
}
