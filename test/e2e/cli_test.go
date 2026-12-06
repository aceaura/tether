//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// runCLI runs the real tether-control binary with an isolated TETHER_HOME and returns
// combined output plus the process exit code.
func runCLI(t *testing.T, home string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(cliBin, args...)
	cmd.Env = append(os.Environ(), "TETHER_HOME="+home)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run tether-control %v: %v", args, err)
	}
	return string(out), code
}

func mustCLI(t *testing.T, home string, wantExit int, args ...string) string {
	t.Helper()
	out, code := runCLI(t, home, args...)
	if code != wantExit {
		t.Fatalf("tether-control %v: exit=%d want=%d\n%s", args, code, wantExit, out)
	}
	return out
}

// TestCLIChain drives the full local stack with real binaries: the CLI
// auto-spawns tether-control-daemon, pairs with a real agent over a real tether-relay,
// lists/inspects/executes/disconnects, and stops the daemon (task 12 manual
// end-to-end acceptance, automated).
func TestCLIChain(t *testing.T) {
	addr := startRelay(t)
	code := startAgent(t, addr)
	home := t.TempDir()
	t.Cleanup(func() { _, _ = runCLI(t, home, "daemon-stop") })

	out := mustCLI(t, home, 0, "connect", code, "--name", "lab", "--relay", "ws://"+addr)
	if !strings.Contains(out, "connected: lab") {
		t.Fatalf("connect output: %s", out)
	}

	out = mustCLI(t, home, 0, "ls", "--json")
	if !strings.Contains(out, "lab") {
		t.Fatalf("ls --json missing lab: %s", out)
	}

	out = mustCLI(t, home, 0, "info", "--shells", "--target", "lab")
	if !strings.Contains(out, "shell") && !strings.Contains(out, "Shell") {
		t.Fatalf("info --shells output: %s", out)
	}

	out = mustCLI(t, home, 0, "exec", "--target", "lab", "--", "echo hello-cli")
	if !strings.Contains(out, "hello-cli") {
		t.Fatalf("exec output: %s", out)
	}

	mustCLI(t, home, 0, "disconnect", "--target", "lab")

	// Empty pool: ls reports no sessions (exit 0); a target-requiring command
	// fails with exit 3 (requirement 6 exit-code table).
	out = mustCLI(t, home, 0, "ls")
	if !strings.Contains(out, "no sessions") {
		t.Fatalf("ls on empty pool: %s", out)
	}
	_, ec := runCLI(t, home, "exec", "--", "echo x")
	if ec != 3 {
		t.Fatalf("exec on empty pool: exit=%d want=3", ec)
	}

	mustCLI(t, home, 0, "daemon-stop")
}

// TestCLIOps covers the input/screen CLI contract end to end: local syntax
// errors never touch the daemon, a gui-mode agent injects input (exit 0),
// a shell-mode agent reports input unsupported (exit 7), and headless agents
// report screen unsupported (exit 7). On Windows the headless env vars are
// inert, so the screen leg does a real capture instead.
func TestCLIOps(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { _, _ = runCLI(t, home, "daemon-stop") })

	// Syntax errors are parsed locally before any daemon contact (exit 2).
	if _, ec := runCLI(t, home, "input", "--", "key:bogus"); ec != 2 {
		t.Fatalf("input syntax error: exit=%d want=2", ec)
	}
	if _, ec := runCLI(t, home, "input", "key:a"); ec != 2 {
		t.Fatalf("input missing --: exit=%d want=2", ec)
	}
	if _, ec := runCLI(t, home, "screen", "--level", "4"); ec != 2 {
		t.Fatalf("screen level out of range: exit=%d want=2", ec)
	}

	addr := startRelay(t)
	// A gui-mode agent runs the ops chain: input must be injected (exit 0).
	guiCode := startAgentOpts(t, addr, []string{"TETHER_MODE=gui"})
	mustCLI(t, home, 0, "connect", guiCode, "--name", "gui", "--relay", "ws://"+addr)
	out := mustCLI(t, home, 0, "input", "--target", "gui", "--", "key:a")
	if strings.Contains(out, "REJECTED") {
		t.Fatalf("gui input must not be rejected: %s", out)
	}

	hdCode := startAgentOpts(t, addr, []string{"DISPLAY=", "WAYLAND_DISPLAY="})
	mustCLI(t, home, 0, "connect", hdCode, "--name", "hd", "--relay", "ws://"+addr)
	if runtime.GOOS == "windows" {
		path := filepath.Join(home, "shot.png")
		mustCLI(t, home, 0, "screen", "--target", "hd", "--o", path)
		if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
			t.Fatalf("screen output file: %v", err)
		}
		path3 := filepath.Join(home, "shot-lv3.png")
		mustCLI(t, home, 0, "screen", "--target", "hd", "--level", "3", "--o", path3)
		fi, err := os.Stat(path3)
		if err != nil || fi.Size() == 0 || fi.Size() > 4<<20 {
			t.Fatalf("level 3 output file: %v size=%d", err, fi.Size())
		}
	} else {
		out = mustCLI(t, home, 7, "screen", "--target", "hd")
		if !strings.Contains(out, "unsupported") {
			t.Fatalf("headless screen output: %s", out)
		}
	}

	// Explicit shell mode is deterministic on every platform: connect
	// reports mode, input/screen precheck-reject with shell_mode, exec works.
	shCode := startAgentOpts(t, addr, []string{"TETHER_MODE=shell"})
	out = mustCLI(t, home, 0, "connect", shCode, "--name", "sh", "--relay", "ws://"+addr)
	if !strings.Contains(out, "mode: shell") {
		t.Fatalf("connect must report shell mode: %s", out)
	}
	out = mustCLI(t, home, 7, "input", "--target", "sh", "--", "key:a")
	if !strings.Contains(out, "shell_mode") && !strings.Contains(out, "unsupported") {
		t.Fatalf("shell input rejection: %s", out)
	}
	out = mustCLI(t, home, 7, "screen", "--target", "sh")
	if !strings.Contains(out, "shell_mode") {
		t.Fatalf("shell screen rejection: %s", out)
	}
	out = mustCLI(t, home, 7, "screen", "--target", "sh", "--level", "2")
	if !strings.Contains(out, "shell_mode") {
		t.Fatalf("quality level must not bypass shell mode gate: %s", out)
	}
	out = mustCLI(t, home, 0, "exec", "--target", "sh", "--", "echo shell-ok")
	if !strings.Contains(out, "shell-ok") {
		t.Fatalf("shell exec must work: %s", out)
	}

	mustCLI(t, home, 0, "daemon-stop")
}
