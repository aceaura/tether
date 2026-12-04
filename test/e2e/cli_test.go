//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// runCLI runs the real tether binary with an isolated TETHER_HOME and returns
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
		t.Fatalf("run tether %v: %v", args, err)
	}
	return string(out), code
}

func mustCLI(t *testing.T, home string, wantExit int, args ...string) string {
	t.Helper()
	out, code := runCLI(t, home, args...)
	if code != wantExit {
		t.Fatalf("tether %v: exit=%d want=%d\n%s", args, code, wantExit, out)
	}
	return out
}

// TestCLIChain drives the full local stack with real binaries: the CLI
// auto-spawns tetherd, pairs with a real agent over a real tether-relay,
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
