package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/aceaura/tether/internal/config"
)

// spawnCommand builds the detached tether-control-daemon command. It is a package
// variable so tests can substitute a helper process; production locates the
// tether-control-daemon binary next to the CLI or on PATH.
var spawnCommand = defaultSpawnCommand

func defaultSpawnCommand() (*exec.Cmd, error) {
	path, err := findDaemonBinary()
	if err != nil {
		return nil, err
	}
	return exec.Command(path), nil
}

func findDaemonBinary() (string, error) {
	name := "tether-control-daemon"
	if runtime.GOOS == "windows" {
		name = "tether-control-daemon.exe"
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), name)
		if _, err := os.Stat(cand); err == nil {
			return cand, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("tether-control-daemon binary not found next to tether-control or on PATH")
}

// Ensure is the CLI-side entry point: it returns a connected RPC client,
// launching the daemon detached and polling for readiness when it is not
// already running (design §9.1, requirement 11A.4).
func Ensure(ctx context.Context) (*Client, error) {
	if c, err := dialClient(ctx); err == nil {
		return c, nil
	}
	release, err := acquireLock()
	if err != nil {
		return nil, fmt.Errorf("daemon launch lock: %w", err)
	}
	defer release()
	// Re-check after taking the lock: another process may have launched it.
	if c, err := dialClient(ctx); err == nil {
		return c, nil
	}
	if err := spawn(); err != nil {
		return nil, err
	}
	if err := waitReady(ctx, StartupTimeout); err != nil {
		return nil, err
	}
	return dialClient(ctx)
}

// dialClient dials the endpoint and confirms readiness with a ping RPC.
func dialClient(ctx context.Context) (*Client, error) {
	dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := Dial(dctx)
	if err != nil {
		return nil, err
	}
	c := NewClient(conn)
	pctx, pcancel := context.WithTimeout(ctx, RPCTimeout)
	defer pcancel()
	var out map[string]string
	if err := c.Call(pctx, "ping", nil, &out); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// spawn starts tether-control-daemon detached from the CLI (Unix setsid, Windows
// DETACHED_PROCESS), logging to config.DaemonLogPath().
func spawn() error {
	cmd, err := spawnCommand()
	if err != nil {
		return err
	}
	cmd.SysProcAttr = detachAttr()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := os.MkdirAll(config.Home(), 0o700); err == nil {
		if f, ferr := os.OpenFile(config.DaemonLogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); ferr == nil {
			cmd.Stdout = f
			cmd.Stderr = f
		}
	}
	return cmd.Start()
}

// waitReady polls the endpoint until a ping RPC succeeds or the deadline
// passes (design §9.1).
func waitReady(ctx context.Context, deadline time.Duration) error {
	end := time.Now().Add(deadline)
	var last error
	for time.Now().Before(end) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c, err := dialClient(ctx)
		if err == nil {
			c.Close()
			return nil
		}
		last = err
		time.Sleep(50 * time.Millisecond)
	}
	if last == nil {
		last = errors.New("no response")
	}
	return fmt.Errorf("daemon not ready within %s: %w", deadline, last)
}
