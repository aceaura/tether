//go:build windows

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"syscall"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// currentUserSID returns the SID string of the process owner.
func currentUserSID() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return tu.User.Sid.String(), nil
}

// Endpoint returns the per-user named pipe path: PipePrefix + user SID
// (requirement 11A.2). Under a TETHER_HOME redirect (tests) a short hash of the
// home is appended so concurrent/sequential test daemons do not collide on the
// single global per-user pipe name; production (TETHER_HOME unset) is exactly
// PipePrefix + SID.
func Endpoint() string {
	sid, err := currentUserSID()
	if err != nil {
		// Fall back to a fixed suffix; the DACL still restricts access.
		return PipePrefix + "default"
	}
	name := PipePrefix + sid
	if h := os.Getenv("TETHER_HOME"); h != "" {
		sum := sha256.Sum256([]byte(h))
		name += "-" + hex.EncodeToString(sum[:4])
	}
	return name
}

// Listen creates the named pipe with a DACL granting access only to the
// current user. Pipe creation is atomic (FILE_FLAG_FIRST_PIPE_INSTANCE): a
// second daemon fails to create the same pipe and exits (requirement 11A.4).
func Listen() (net.Listener, error) {
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	// Protected DACL: generic-all to the owning user only, no inherited ACEs.
	sddl := fmt.Sprintf("D:P(A;;GA;;;%s)", sid)
	return winio.ListenPipe(Endpoint(), &winio.PipeConfig{SecurityDescriptor: sddl})
}

// Dial connects to the daemon's named pipe.
func Dial(ctx context.Context) (net.Conn, error) {
	return winio.DialPipeContext(ctx, Endpoint())
}

// acquireLock is a no-op on Windows: named-pipe creation atomicity already
// resolves concurrent launches (design §9.1).
func acquireLock() (func(), error) {
	return func() {}, nil
}

// detachAttr returns the SysProcAttr that detaches the spawned daemon from
// the CLI console (Windows DETACHED_PROCESS, requirement 11A.4).
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
}
