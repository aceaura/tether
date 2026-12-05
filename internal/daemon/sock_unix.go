//go:build !windows

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/aceaura/tether/internal/config"
)

// Endpoint returns the Unix socket path. TETHER_HOME (test redirect) wins;
// otherwise $XDG_RUNTIME_DIR/tether/tether-control-daemon.sock, falling back to
// ~/.tether/tether-control-daemon.sock (requirement 11A.2).
func Endpoint() string {
	if os.Getenv("TETHER_HOME") == "" {
		if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
			return filepath.Join(xdg, "tether", SocketName)
		}
	}
	return filepath.Join(config.Home(), SocketName)
}

// Listen creates the parent directory 0700, clears a stale socket file and
// listens with the socket chmod'd to 0600 (requirement 11A.2). A live socket
// (another daemon already listening) is an error, never silently replaced.
func Listen() (net.Listener, error) {
	path := Endpoint()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// MkdirAll leaves an existing directory's mode alone; tighten it explicitly.
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err == nil {
		// A connectable socket means a daemon is already serving it.
		c, derr := net.DialTimeout("unix", path, 200*time.Millisecond)
		if derr == nil {
			c.Close()
			return nil, errors.New("daemon already listening on " + path)
		}
		// Stale socket left by a dead daemon: remove before binding.
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Dial connects to the daemon's Unix socket.
func Dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", Endpoint())
}

// acquireLock takes an exclusive flock on config.LockPath() to serialize
// concurrent daemon launches (requirement 11A.4). The returned func releases
// it. The lock file is advisory and may persist; that is harmless.
func acquireLock() (func(), error) {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(config.LockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// detachAttr returns the SysProcAttr that detaches the spawned daemon from
// the CLI's process group/session (Unix setsid, requirement 11A.4).
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
