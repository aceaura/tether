//go:build windows

package caps

import (
	"context"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// osVersion reports the true kernel version via RtlGetVersion (unaffected by
// compatibility-manifest lies), formatted like 10.0.22631 (design §5.2).
func osVersion(ctx context.Context) string {
	v := windows.RtlGetVersion()
	return fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}

// isElevated queries TokenElevation on the current process token.
func isElevated() bool {
	var tok windows.Token
	err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok)
	if err != nil {
		return false
	}
	defer tok.Close()
	var elevation uint32
	var retLen uint32
	err = windows.GetTokenInformation(
		tok,
		windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevation)),
		uint32(unsafe.Sizeof(elevation)),
		&retLen,
	)
	if err != nil {
		return false
	}
	return elevation != 0
}

// consoleCodepage returns GetConsoleOutputCP, falling back to GetACP when
// there is no console (e.g. a detached process).
func consoleCodepage() int {
	if cp, err := windows.GetConsoleOutputCP(); err == nil && cp != 0 {
		return int(cp)
	}
	return int(windows.GetACP())
}

// wslDistros runs `wsl.exe -l -q` and decodes its UTF-16LE (BOM-prefixed)
// output. Missing wsl.exe yields nil, not an error. The injectable core
// lives in probe.go so the decode path is testable on every platform.
func wslDistros(ctx context.Context) []string {
	return newProber(Options{}).wslDistros(ctx)
}
