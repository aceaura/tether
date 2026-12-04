//go:build !windows

package shell

import (
	"os/exec"
	"syscall"
	"time"

	"github.com/aceaura/tether/internal/caps"
)

// prepareCmdLine is a no-op on Unix: exec passes argv verbatim.
func prepareCmdLine(_ *exec.Cmd, _ caps.Shell, _ []string) {}

// setProcAttr puts the child into its own process group so the whole
// descendant tree can be signalled at once via -pgid (design §6.4).
func setProcAttr(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killTree sends SIGTERM to the child's process group, then escalates to
// SIGKILL after KillGraceTimeout. The escalation runs in a goroutine so
// Run is not blocked for the full grace period when SIGTERM already
// worked (the tree must be gone within ~1s of the timeout, §6.7).
func killTree(c *exec.Cmd) error {
	if c.Process == nil {
		return nil
	}
	// With Setpgid the child's pgid equals its pid.
	pgid := c.Process.Pid
	if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil {
		// Group already gone (or never created): kill the child alone.
		return c.Process.Kill()
	}
	go func() {
		time.Sleep(KillGraceTimeout)
		// ESRCH when the group is already dead — harmless.
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}()
	return nil
}

// unixTree kills by process group; there is no extra resource to close.
type unixTree struct{ c *exec.Cmd }

func (t unixTree) kill() error { return killTree(t.c) }
func (t unixTree) close()      {}

// startProcess applies setProcAttr and starts the command.
func startProcess(c *exec.Cmd) (treeKiller, error) {
	setProcAttr(c)
	if err := c.Start(); err != nil {
		return nil, err
	}
	return unixTree{c: c}, nil
}

// currentCodepage: Unix has no console codepage concept; 0 makes
// DecodeOutput read UTF-8 with the lossless fallback (design §6.5).
func currentCodepage() int { return 0 }
