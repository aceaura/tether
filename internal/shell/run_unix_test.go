//go:build !windows

package shell

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/caps"
)

// TestRunTimeoutKillsTree: sh backgrounds a sleep and waits; after the
// 2s timeout the whole process group must be signalled and the child
// must disappear within 1s (design §6.7).
func TestRunTimeoutKillsTree(t *testing.T) {
	path, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	s := caps.Shell{Name: "sh", Family: caps.FamilyPOSIX, Path: path}

	start := time.Now()
	out, err := Run(context.Background(), Request{
		Cmd:     "sleep 60 & echo $!; wait",
		Shell:   s,
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.TimedOut {
		t.Fatal("TimedOut must be true")
	}
	// SIGTERM kills sh and sleep immediately; Run must not block for
	// the full KillGraceTimeout.
	if elapsed := time.Since(start); elapsed > 2*time.Second+1500*time.Millisecond {
		t.Fatalf("Run took %s after a 2s timeout; tree kill is too slow", elapsed)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out.Stdout))
	if err != nil {
		t.Fatalf("child pid not captured in stdout %q: %v", out.Stdout, err)
	}
	// The backgrounded child must disappear within 1s of the timeout.
	deadline := time.Now().Add(1 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); err != nil {
			break // gone (ESRCH)
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d still alive 1s after timeout", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
