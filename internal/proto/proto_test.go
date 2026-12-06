package proto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const testSecret = "test-secret"

func TestCommandSignVerifyRoundTrip(t *testing.T) {
	c := Command{ID: NewID(), TS: time.Now().Unix(), Cmd: "kubectl get pods -A", Timeout: 60}
	SignCommand(testSecret, &c)
	if err := VerifyCommand(testSecret, c); err != nil {
		t.Fatalf("valid command rejected: %v", err)
	}
}

func TestVerifyCommandRejectsTampering(t *testing.T) {
	c := Command{ID: NewID(), TS: time.Now().Unix(), Cmd: "kubectl get pods", Shell: "bash", Client: "kiro", Timeout: 60}
	SignCommand(testSecret, &c)
	tampered := c
	tampered.Cmd = "rm -rf /"
	if err := VerifyCommand(testSecret, tampered); err == nil {
		t.Fatal("tampered command accepted")
	}
	tamperedShell := c
	tamperedShell.Shell = "pwsh"
	if err := VerifyCommand(testSecret, tamperedShell); err == nil {
		t.Fatal("tampered shell accepted")
	}
	tamperedClient := c
	tamperedClient.Client = "evil"
	if err := VerifyCommand(testSecret, tamperedClient); err == nil {
		t.Fatal("tampered client accepted")
	}
	c2 := Command{ID: NewID(), TS: time.Now().Unix(), Cmd: "ls", Timeout: 60}
	SignCommand("wrong-secret", &c2)
	if err := VerifyCommand(testSecret, c2); err == nil {
		t.Fatal("wrong-secret command accepted")
	}
}

func TestVerifyCommandRejectsStale(t *testing.T) {
	c := Command{ID: NewID(), TS: time.Now().Add(-10 * time.Minute).Unix(), Cmd: "ls", Timeout: 60}
	SignCommand(testSecret, &c)
	if err := VerifyCommand(testSecret, c); err == nil {
		t.Fatal("stale command accepted")
	}
	future := Command{ID: NewID(), TS: time.Now().Add(10 * time.Minute).Unix(), Cmd: "ls", Timeout: 60}
	SignCommand(testSecret, &future)
	if err := VerifyCommand(testSecret, future); err == nil {
		t.Fatal("future-dated command accepted")
	}
}

func TestResultAndHeartbeatRoundTrip(t *testing.T) {
	r := Result{ID: "x", TS: time.Now().Unix(), ExitCode: 0, Shell: "bash", DurationMs: 842, Stdout: "ok"}
	SignResult(testSecret, &r)
	if !VerifyResult(testSecret, r) {
		t.Fatal("valid result rejected")
	}
	r.Stdout = "tampered"
	if VerifyResult(testSecret, r) {
		t.Fatal("tampered result accepted")
	}

	h := Heartbeat{ID: "heartbeat", TS: time.Now().Unix(), Identity: "arn:aws:sts::123:assumed-role/X/Y", Host: "cloudshell", TTLLeftS: 7200}
	SignHeartbeat(testSecret, &h)
	if !VerifyHeartbeat(testSecret, h) {
		t.Fatal("valid heartbeat rejected")
	}
	h.Identity = "arn:aws:sts::999:assumed-role/Evil/Evil"
	if VerifyHeartbeat(testSecret, h) {
		t.Fatal("tampered heartbeat accepted")
	}
}

func TestCtrlRoundTrip(t *testing.T) {
	c := Ctrl{ID: NewID(), TS: time.Now().Unix(), Type: "caps_request", Data: json.RawMessage(`{"v":1}`)}
	SignCtrl(testSecret, &c)
	if err := VerifyCtrl(testSecret, c); err != nil {
		t.Fatalf("valid ctrl rejected: %v", err)
	}
	c.Data = json.RawMessage(`{"v":2}`)
	if err := VerifyCtrl(testSecret, c); err == nil {
		t.Fatal("tampered ctrl accepted")
	}
	c2 := Ctrl{ID: NewID(), TS: time.Now().Unix(), Type: "bye"}
	SignCtrl("wrong-secret", &c2)
	if err := VerifyCtrl(testSecret, c2); err == nil {
		t.Fatal("wrong-secret ctrl accepted")
	}
}

func TestTruncate(t *testing.T) {
	big := strings.Repeat("a", MaxOutputBytes*2)
	out, _, truncated := Truncate(big, "")
	if !truncated {
		t.Fatal("expected truncated=true")
	}
	if len(out) > MaxOutputBytes+32 {
		t.Fatalf("stdout not capped: %d bytes", len(out))
	}
	smallOut, smallErr, truncated := Truncate("hello", "world")
	if truncated || smallOut != "hello" || smallErr != "world" {
		t.Fatal("small payload should pass through untouched")
	}
}

func TestTruncateKeepsHeadAndTail(t *testing.T) {
	const headMark, tailMark = "HEAD-MARKER\n", "\nTAIL-MARKER"
	big := headMark + strings.Repeat("x", MaxOutputBytes*2) + tailMark
	out, errStr, truncated := Truncate(big, "")
	if !truncated {
		t.Fatal("expected truncated=true")
	}
	if !strings.HasPrefix(out, headMark) {
		t.Fatal("head marker lost")
	}
	if !strings.HasSuffix(out, tailMark) {
		t.Fatal("tail marker lost")
	}
	if !strings.Contains(out, "[truncated") {
		t.Fatal("truncation marker missing")
	}
	if len(out) > MaxOutputBytes {
		t.Fatalf("stdout over budget: %d bytes", len(out))
	}
	if errStr != "" {
		t.Fatalf("empty stderr changed: %q", errStr)
	}

	// stderr gets at most a quarter of the budget.
	_, errOut, truncated := Truncate("ok", strings.Repeat("e", MaxOutputBytes))
	if !truncated {
		t.Fatal("expected stderr truncation")
	}
	if len(errOut) > MaxOutputBytes/4 {
		t.Fatalf("stderr over budget: %d bytes", len(errOut))
	}
}

func TestTruncateSmallPassthrough(t *testing.T) {
	out, errStr, truncated := Truncate("hello", "world")
	if truncated || out != "hello" || errStr != "world" {
		t.Fatal("small payload should pass through untouched")
	}
}
