package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAuditWritesTimestampedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "client-audit.log")
	a, err := NewAudit(path)
	if err != nil {
		t.Fatalf("new audit: %v", err)
	}
	a.Logf("SEND input id=%s purpose=%q", "abc", "打开记事本")
	a.Logf("EXEC screen id=%s thumb=%q", "def", `C:\x\screens\abc.jpg`)
	if err := a.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), string(raw))
	}
	if !strings.Contains(lines[0], "SEND input id=abc purpose=\"打开记事本\"") {
		t.Fatalf("line 0 = %q", lines[0])
	}
	if !strings.Contains(lines[1], "EXEC screen id=def thumb=") {
		t.Fatalf("line 1 = %q", lines[1])
	}
	// %q quoting means the parser must unescape; round-trip the quoted value.
	quoted := lines[1][strings.Index(lines[1], "thumb=")+len("thumb="):]
	got, err := strconv.Unquote(quoted)
	if err != nil {
		t.Fatalf("unquote %q: %v", quoted, err)
	}
	if got != `C:\x\screens\abc.jpg` {
		t.Fatalf("thumb path = %q", got)
	}
	// Same shape as agentcore.Audit: RFC3339 timestamp, space, verb.
	for _, l := range lines {
		if len(l) < 20 || l[4] != '-' || l[10] != 'T' {
			t.Fatalf("line is not RFC3339-prefixed: %q", l)
		}
	}
}

func TestAuditNilSafe(t *testing.T) {
	var a *Audit
	a.Logf("START sid=%s", "x") // must not panic
	if err := a.Close(); err != nil {
		t.Fatalf("close nil: %v", err)
	}
	real, err := NewAudit(filepath.Join(t.TempDir(), "ok.log"))
	if err != nil {
		t.Fatalf("new audit: %v", err)
	}
	real.Logf("START sid=%s", "y")
	if err := real.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}
