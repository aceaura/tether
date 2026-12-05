package elevate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTailPump(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tl := &tail{path: path}
	appendTo(t, path, "first\nsecond")
	if got := tl.pump(); len(got) != 1 || got[0] != "first" {
		t.Fatalf("partial line must wait for its newline: %q", got)
	}
	appendTo(t, path, "\nthird\r\n")
	got := tl.pump()
	if len(got) != 2 || got[0] != "second" || got[1] != "third" {
		t.Fatalf("pump = %q", got)
	}
	if got := tl.pump(); got != nil {
		t.Fatalf("no new bytes must yield no lines: %q", got)
	}
	// The wrapper truncates the file when it opens the redirect.
	if err := os.WriteFile(path, []byte("restarted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := tl.pump(); len(got) != 1 || got[0] != "restarted" {
		t.Fatalf("after truncation pump = %q", got)
	}
}

func TestTailSplitMultibyte(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tl := &tail{path: path}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// Write the first two bytes of a 3-byte rune, pump, then the rest.
	if _, err := f.WriteString("配"); err != nil {
		t.Fatal(err)
	}
	if got := tl.pump(); got != nil {
		t.Fatalf("incomplete rune must not emit: %q", got)
	}
	if _, err := f.WriteString("对码 ABCD-1234\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	got := tl.pump()
	if len(got) != 1 || got[0] != "配对码 ABCD-1234" {
		t.Fatalf("pump = %q", got)
	}
}

func TestReadInt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pid.txt")
	if _, ok := readInt(path); ok {
		t.Fatal("missing file must not parse")
	}
	if err := os.WriteFile(path, []byte(" 4242\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, ok := readInt(path)
	if !ok || v != 4242 {
		t.Fatalf("readInt = %d %v", v, ok)
	}
	if err := os.WriteFile(path, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readInt(path); ok {
		t.Fatal("mid-write empty file must not parse")
	}
}

func TestStartRejectsUnsafeValues(t *testing.T) {
	dir := t.TempDir()
	_, err := Start(Options{
		Binary: "/usr/local/bin/tether-agent",
		Args:   []string{"-name", `bad"label`},
		Dir:    dir,
	})
	if err == nil {
		t.Fatal("Start accepted a value containing a double quote")
	}
	if _, err := Start(Options{Binary: "/b", Dir: dir, Env: map[string]string{"K": "a\nb"}}); err == nil {
		t.Fatal("Start accepted an env value containing a line break")
	}
}

func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestWriteScripts(t *testing.T) {
	dir := t.TempDir()
	s := &Session{
		dir:      dir,
		logPath:  filepath.Join(dir, "agent.log"),
		pidPath:  filepath.Join(dir, "pid.txt"),
		exitPath: filepath.Join(dir, "exit.txt"),
	}
	o := Options{
		Binary: "/usr/local/bin/tether-agent",
		Args:   []string{"-name", "lab-admin"},
		Env:    map[string]string{"TETHER_HOME": "/home/u/.tether"},
		Dir:    dir,
	}
	if err := s.writeScripts(o); err != nil {
		t.Fatal(err)
	}
	name := "run.sh"
	if runtime.GOOS == "windows" {
		name = "run.cmd"
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "lab-admin") || !strings.Contains(string(b), "TETHER_HOME") {
		t.Fatalf("%s missing args or env:\n%s", name, b)
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(filepath.Join(dir, "launch.ps1")); err != nil {
			t.Fatalf("launch.ps1: %v", err)
		}
		return
	}
	st, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("run.sh mode = %v, want 0700", st.Mode().Perm())
	}
}
