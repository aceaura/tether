package elevate

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFirstUnsafe(t *testing.T) {
	if bad := firstUnsafe("C:\\bin\\tether-agent.exe", "lab", "wss://x/ws"); bad != "" {
		t.Fatalf("safe values rejected: %q", bad)
	}
	for _, bad := range []string{`a"b`, "a\nb", "a\rb"} {
		if got := firstUnsafe("ok", bad); got != bad {
			t.Errorf("firstUnsafe(%q) = %q, want it reported", bad, got)
		}
	}
}

func TestRunCmd(t *testing.T) {
	got := runCmd(`C:\bin\tether-agent.exe`, []string{"-name", "lab-admin"}, map[string]string{"HTTPS_PROXY": "http://127.0.0.1:7897"}, `C:\log\agent.log`)
	want := "@echo off\r\n" +
		"set \"HTTPS_PROXY=http://127.0.0.1:7897\"\r\n" +
		"\"C:\\bin\\tether-agent.exe\" \"-name\" \"lab-admin\" > \"C:\\log\\agent.log\" 2>&1\r\n"
	if got != want {
		t.Fatalf("runCmd:\n%q\nwant\n%q", got, want)
	}
	if !strings.Contains(runCmd("a%b.exe", nil, map[string]string{"K": "100%"}, "l"), "a%%b.exe") {
		t.Error("cmd must escape % as %%")
	}
}

func TestLaunchPs1(t *testing.T) {
	got := launchPs1(`C:\home\elevated`)
	for _, want := range []string{
		"Start-Process -FilePath 'C:\\home\\elevated\\run.cmd' -PassThru -WindowStyle Hidden",
		"Set-Content -LiteralPath 'C:\\home\\elevated\\pid.txt' -Value $p.Id",
		"Set-Content -LiteralPath 'C:\\home\\elevated\\exit.txt' -Value $p.ExitCode",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("launchPs1 missing %q:\n%s", want, got)
		}
	}
}

func TestRunSh(t *testing.T) {
	dir := filepath.Join("/home", "u", ".tether", "elevated")
	logPath := filepath.Join(dir, "agent.log")
	got := runSh("/usr/local/bin/tether-agent", []string{"-name", "lab-admin"},
		map[string]string{"HTTPS_PROXY": "http://127.0.0.1:7897"}, logPath, dir)
	want := "#!/bin/sh\n" +
		"HTTPS_PROXY='http://127.0.0.1:7897'\nexport HTTPS_PROXY\n" +
		"nohup '/usr/local/bin/tether-agent' '-name' 'lab-admin' > " + shQuote(logPath) + " 2>&1 &\n" +
		"pid=$!\n" +
		"echo \"$pid\" > " + shQuote(filepath.Join(dir, "pid.txt")) + "\n" +
		"wait \"$pid\"\n" +
		"echo \"$?\" > " + shQuote(filepath.Join(dir, "exit.txt")) + "\n"
	if got != want {
		t.Fatalf("runSh:\n%q\nwant\n%q", got, want)
	}
	if !strings.Contains(runSh("/b", []string{"it's"}, nil, "/l", "/d"), `'it'\''s'`) {
		t.Error("sh must escape single quotes")
	}
}

func TestSortedKeys(t *testing.T) {
	got := sortedKeys(map[string]string{"B": "2", "A": "1", "C": "3"})
	if strings.Join(got, ",") != "A,B,C" {
		t.Fatalf("sortedKeys = %v", got)
	}
}
