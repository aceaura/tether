package shell

import (
	"context"
	"encoding/base64"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/aceaura/tether/internal/caps"
)

// testShell finds a real shell on this machine via exec.LookPath:
// Git Bash's bash.exe or cmd.exe on Windows, bash/sh on Unix.
func testShell(t *testing.T) caps.Shell {
	t.Helper()
	type cand struct {
		binary string
		family caps.Family
		name   string
	}
	var candidates []cand
	if runtime.GOOS == "windows" {
		candidates = []cand{
			{"bash.exe", caps.FamilyPOSIX, "bash"},
			{"sh.exe", caps.FamilyPOSIX, "sh"},
			{"cmd.exe", caps.FamilyCmd, "cmd"},
		}
	} else {
		candidates = []cand{
			{"bash", caps.FamilyPOSIX, "bash"},
			{"sh", caps.FamilyPOSIX, "sh"},
		}
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c.binary); err == nil {
			return caps.Shell{Name: c.name, Family: c.family, Path: p}
		}
	}
	t.Skip("no suitable shell found on this machine")
	return caps.Shell{}
}

func TestBuildPosix(t *testing.T) {
	s := caps.Shell{Name: "bash", Family: caps.FamilyPOSIX, Path: "/bin/bash"}
	got, err := Build(s, "echo hi")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := []string{"/bin/bash", "-c", "echo hi"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestBuildPowerShellEncoded(t *testing.T) {
	s := caps.Shell{Name: "powershell", Family: caps.FamilyPowerShell, Path: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`}
	cmd := `Write-Output "hi $env:COMPUTERNAME"`
	got, err := Build(s, cmd)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	wantFlags := []string{s.Path, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text", "-EncodedCommand"}
	if len(got) != len(wantFlags)+1 {
		t.Fatalf("argv length = %d, want %d (%q)", len(got), len(wantFlags)+1, got)
	}
	for i, f := range wantFlags {
		if got[i] != f {
			t.Fatalf("argv[%d] = %q, want %q", i, got[i], f)
		}
	}
	raw, err := base64.StdEncoding.DecodeString(got[len(got)-1])
	if err != nil {
		t.Fatalf("-EncodedCommand is not base64: %v", err)
	}
	if len(raw)%2 != 0 {
		t.Fatalf("decoded length %d is not UTF-16LE", len(raw))
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	script := string(utf16.Decode(units))
	if !strings.Contains(script, "$ErrorActionPreference='Continue'") ||
		!strings.Contains(script, "$ProgressPreference='SilentlyContinue'") ||
		!strings.Contains(script, "[System.Text.UTF8Encoding]::new($false)") {
		t.Fatalf("decoded script missing preamble:\n%s", script)
	}
	if !strings.Contains(script, cmd) {
		t.Fatalf("decoded script missing original command:\n%s", script)
	}
}

func TestBuildCmd(t *testing.T) {
	s := caps.Shell{Name: "cmd", Family: caps.FamilyCmd, Path: `C:\Windows\System32\cmd.exe`}
	got, err := Build(s, "echo hi")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := []string{s.Path, "/d", "/s", "/c", "echo hi"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestBuildWSL(t *testing.T) {
	s := caps.Shell{Name: "wsl:Ubuntu", Family: caps.FamilyPOSIX, Path: "wsl.exe"}
	got, err := Build(s, "echo hi")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := []string{"wsl.exe", "-d", "Ubuntu", "--", "bash", "-c", "echo hi"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestBuildUnknownFamily(t *testing.T) {
	s := caps.Shell{Name: "weird", Family: caps.Family("weird"), Path: "/bin/weird"}
	got, err := Build(s, "echo hi")
	if err == nil {
		t.Fatalf("unknown family must error, got argv %q", got)
	}
	if got != nil {
		t.Fatalf("argv must be nil on error, got %q", got)
	}
}

func TestScrubEnvRemovesSecrets(t *testing.T) {
	secrets := []string{"TETHER_SECRET", "TETHER_SECRET_FILE", "TETHER_PAIR_CODE", "TETHER_RELAY_URL"}
	for _, k := range secrets {
		t.Setenv(k, "sensitive-value")
	}
	env := ScrubEnv()
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		for _, k := range secrets {
			if strings.EqualFold(name, k) {
				t.Fatalf("scrubbed env still contains %s", k)
			}
		}
	}
	// Non-secret entries must survive.
	found := false
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); strings.EqualFold(name, "PATH") {
			found = true
		}
	}
	if !found {
		t.Fatal("scrubbed env lost PATH")
	}
}

func TestInjectEnvOverrides(t *testing.T) {
	base := []string{"TERM=xterm", "FOO=bar"}
	env := InjectEnv(base)
	counts := map[string]int{}
	values := map[string]string{}
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		counts[name]++
		values[name] = val
	}
	if counts["TERM"] != 1 || values["TERM"] != "dumb" {
		t.Fatalf("TERM: count=%d value=%q, want exactly one TERM=dumb", counts["TERM"], values["TERM"])
	}
	if values["FOO"] != "bar" {
		t.Fatal("unrelated base entry FOO lost")
	}
	want := map[string]string{
		"TERM": "dumb", "PAGER": "cat", "GIT_PAGER": "cat",
		"GIT_TERMINAL_PROMPT": "0", "NO_COLOR": "1", "CLICOLOR": "0",
		"DEBIAN_FRONTEND": "noninteractive", "PYTHONUNBUFFERED": "1",
		"PYTHONIOENCODING": "utf-8",
	}
	for k, v := range want {
		if counts[k] != 1 || values[k] != v {
			t.Fatalf("%s: count=%d value=%q, want exactly one %s=%s", k, counts[k], values[k], k, v)
		}
	}
}

func TestStripANSI(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\x1b[31mred\x1b[0m", "red"},
		{"\x1b[2J\x1b[1;1Hclean", "clean"},
		{"\x1b]0;window title\x07text", "text"},
		{"\x1b]0;title\x1b\\ok", "ok"},
		{"\x1bMrev", "rev"},
		{"\x1b(Bplain", "plain"},
		{"no escapes", "no escapes"},
	}
	for _, c := range cases {
		if got := Strip(c.in); got != c.want {
			t.Errorf("Strip(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeNewlines(t *testing.T) {
	if got := NormalizeNewlines("a\r\nb\rc"); got != "a\nb\nc" {
		t.Fatalf("NormalizeNewlines = %q, want %q", got, "a\nb\nc")
	}
}

func TestDecodeGBK(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("中文"))
	if err != nil {
		t.Fatalf("encode GBK: %v", err)
	}
	if got := DecodeOutput(gbk, 936, caps.FamilyCmd); got != "中文" {
		t.Fatalf("DecodeOutput(GBK, 936) = %q, want %q", got, "中文")
	}
}

func TestDecodeFallbackInvalid(t *testing.T) {
	// Invalid UTF-8 with an unknown codepage: must not panic and must
	// not produce U+FFFD replacement mojibake (latin1 is lossless).
	b := []byte{0xff, 0xfe, 'A'}
	got := DecodeOutput(b, 99999, caps.FamilyCmd)
	if strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("fallback produced replacement chars: %q", got)
	}
	want := string([]rune{0xff, 0xfe, 'A'})
	if got != want {
		t.Fatalf("fallback = %q, want lossless latin1 %q", got, want)
	}
	// Valid UTF-8 with codepage 0 (Unix) passes through unchanged.
	if got := DecodeOutput([]byte("你好"), 0, caps.FamilyPOSIX); got != "你好" {
		t.Fatalf("UTF-8 passthrough = %q, want %q", got, "你好")
	}
}

func TestRunExitCode(t *testing.T) {
	s := testShell(t)
	out, err := Run(context.Background(), Request{
		Cmd: "exit 3", Shell: s, Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.ExitCode != 3 {
		t.Fatalf("ExitCode = %d, want 3 (stderr=%q)", out.ExitCode, out.Stderr)
	}
	if out.TimedOut {
		t.Fatal("TimedOut must be false")
	}
}

func TestRunStdinClosed(t *testing.T) {
	s := testShell(t)
	cmd := "cat"
	if s.Family == caps.FamilyCmd {
		// cmd.exe has no cat; `more` also reads stdin and must see EOF
		// immediately from the null device.
		cmd = "more"
	}
	start := time.Now()
	out, err := Run(context.Background(), Request{
		Cmd: cmd, Shell: s, Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.TimedOut {
		t.Fatal("stdin-reading command hung until timeout; stdin is not closed")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("command took %s; stdin EOF should be immediate", elapsed)
	}
	if out.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0 (stderr=%q)", out.ExitCode, out.Stderr)
	}
}

func TestValidateCwdMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if err := ValidateCwd(missing); err == nil {
		t.Fatal("missing dir must error")
	}
	if err := ValidateCwd(t.TempDir()); err != nil {
		t.Fatalf("existing dir must pass: %v", err)
	}
	if err := ValidateCwd(""); err != nil {
		t.Fatalf("empty cwd (inherit) must pass: %v", err)
	}
}
