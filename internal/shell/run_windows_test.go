//go:build windows

package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/caps"
)

// TestRunCmdQuotedRedirect: a quoted redirect target must survive cmd.exe's
// own command-line parsing — Go's MSVCRT \" escaping would corrupt it
// (design §6.2, prepareCmdLine).
func TestRunCmdQuotedRedirect(t *testing.T) {
	cmdPath, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Skip("cmd.exe not found")
	}
	target := filepath.Join(t.TempDir(), "out.txt")
	out, err := Run(context.Background(), Request{
		Cmd:     fmt.Sprintf(`echo x>>"%s"`, target),
		Shell:   caps.Shell{Name: "cmd", Family: caps.FamilyCmd, Path: cmdPath},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%q", out.ExitCode, out.Stderr)
	}
	b, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("redirect target missing: %v", err)
	}
	if !strings.Contains(string(b), "x") {
		t.Fatalf("content=%q", b)
	}
}

// TestRunTimeoutKillsTree: cmd starts a background ping (start /b) plus a
// foreground ping; after the timeout every process in the Job Object
// must be gone (design §6.7). A unique TEST-NET-1 address marks our
// pings so the CIM query cannot match unrelated processes.
func TestRunTimeoutKillsTree(t *testing.T) {
	cmdPath, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Skip("cmd.exe not found")
	}
	psPath, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not found for verification")
	}
	s := caps.Shell{Name: "cmd", Family: caps.FamilyCmd, Path: cmdPath}
	ip := fmt.Sprintf("192.0.2.%d", time.Now().UnixNano()%250+1)

	start := time.Now()
	out, err := Run(context.Background(), Request{
		Cmd:     fmt.Sprintf("start /b ping -t %s >NUL & ping -t %s >NUL", ip, ip),
		Shell:   s,
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.TimedOut {
		t.Fatal("TimedOut must be true")
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("Run took %s after a 2s timeout; job kill is too slow", elapsed)
	}

	// Verify via Win32_Process that no ping with our marker address
	// survives, polling briefly for process teardown to settle.
	query := fmt.Sprintf(
		`(Get-CimInstance Win32_Process -Filter "Name='ping.exe'" | Where-Object { $_.CommandLine -like '*%s*' } | Measure-Object).Count`, ip)
	deadline := time.Now().Add(5 * time.Second)
	for {
		raw, qerr := exec.Command(psPath, "-NoProfile", "-NonInteractive", "-Command", query).Output()
		if qerr == nil && strings.TrimSpace(string(raw)) == "0" {
			break // whole job is dead
		}
		if time.Now().After(deadline) {
			t.Fatalf("ping processes with marker %s still alive after timeout (last count=%q err=%v)",
				ip, strings.TrimSpace(string(raw)), qerr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestNoGrandchildEscapesJob (v1 task 15, design §6.4): the child is
// created CREATE_SUSPENDED and only resumed after assignJob, so even a
// grandchild spawned in the very first instant of the script (cmd's
// `start /b` fires within microseconds of resume — the old race window)
// must be inside the job and killed on timeout. A unique TEST-NET-1
// address marks our pings so the CIM query cannot match unrelated
// processes.
func TestNoGrandchildEscapesJob(t *testing.T) {
	cmdPath, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Skip("cmd.exe not found")
	}
	psPath, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not found for verification")
	}
	s := caps.Shell{Name: "cmd", Family: caps.FamilyCmd, Path: cmdPath}
	ip := fmt.Sprintf("192.0.2.%d", time.Now().UnixNano()%250+1)

	start := time.Now()
	out, err := Run(context.Background(), Request{
		// The background ping is the "grandchild" spawned immediately at
		// script start; the foreground ping keeps cmd alive until timeout.
		Cmd:     fmt.Sprintf("start /b ping -t %s >NUL & ping -t %s >NUL", ip, ip),
		Shell:   s,
		Timeout: 1 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.TimedOut {
		t.Fatal("TimedOut must be true")
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("Run took %s after a 1s timeout; job kill is too slow", elapsed)
	}

	// Verify via Win32_Process that no ping with our marker address —
	// including the immediately spawned background one — survives,
	// polling briefly for process teardown to settle.
	query := fmt.Sprintf(
		`(Get-CimInstance Win32_Process -Filter "Name='ping.exe'" | Where-Object { $_.CommandLine -like '*%s*' } | Measure-Object).Count`, ip)
	deadline := time.Now().Add(5 * time.Second)
	for {
		raw, qerr := exec.Command(psPath, "-NoProfile", "-NonInteractive", "-Command", query).Output()
		if qerr == nil && strings.TrimSpace(string(raw)) == "0" {
			break // grandchild died with the job too
		}
		if time.Now().After(deadline) {
			t.Fatalf("grandchild ping with marker %s escaped the job (last count=%q err=%v)",
				ip, strings.TrimSpace(string(raw)), qerr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
