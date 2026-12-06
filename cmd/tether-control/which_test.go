package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/daemon"
)

// capsWithLong builds a minimal manifest with the given session mode.
func capsWithLong(long bool) caps.Capabilities {
	return caps.Capabilities{
		OS: "linux", Arch: "amd64", Hostname: "h", User: "u",
		Mode: "gui", TTLLeftS: 3600, Long: long, AgentVersion: "test",
	}
}

// writeFakeBinary creates a placeholder file named like the real binary.
func writeFakeBinary(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, binaryFileName(name))
	if err := os.WriteFile(p, []byte("fake"), 0o755); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

// stubBinarySources points the install / assets lookups at temp dirs so the
// resolution order can be exercised without touching the real machine.
func stubBinarySources(t *testing.T, install, assets []string) {
	t.Helper()
	oldInstall, oldAssets := installDirsFn, assetDirsFn
	installDirsFn = func() []string { return install }
	assetDirsFn = func() []string { return assets }
	t.Cleanup(func() { installDirsFn, assetDirsFn = oldInstall, oldAssets })
}

func byName(locs []binaryLoc) map[string]binaryLoc {
	m := make(map[string]binaryLoc, len(locs))
	for _, l := range locs {
		m[l.Name] = l
	}
	return m
}

// TestWhichResolutionOrder walks env > path > install > assets by removing one
// layer at a time (multi-session-desktop requirement 8.1).
func TestWhichResolutionOrder(t *testing.T) {
	envDir, pathDir := t.TempDir(), t.TempDir()
	installDir, assetsDir := t.TempDir(), t.TempDir()

	envControl := writeFakeBinary(t, envDir, "tether-control")
	envDaemon := writeFakeBinary(t, envDir, "tether-control-daemon")
	envAgent := writeFakeBinary(t, envDir, "tether-agent")
	for _, d := range []string{pathDir, installDir, assetsDir} {
		for _, n := range whichBinaries {
			writeFakeBinary(t, d, n)
		}
	}
	stubBinarySources(t, []string{installDir}, []string{assetsDir})

	t.Setenv("TETHER_CLI_BIN", envControl)
	t.Setenv("TETHER_AGENT_BIN", envAgent)
	t.Setenv("PATH", pathDir)

	got := byName(resolveBinaries())
	// 1. env wins for every binary; the daemon is the sibling of TETHER_CLI_BIN
	//    because launch.go requires it next to the CLI.
	for _, tc := range []struct{ name, path string }{
		{"tether-control", envControl},
		{"tether-control-daemon", envDaemon},
		{"tether-agent", envAgent},
	} {
		l := got[tc.name]
		if !l.Found || l.Source != sourceEnv {
			t.Fatalf("%s: got %+v, want source=env", tc.name, l)
		}
		if l.Path != tc.path {
			t.Fatalf("%s: path = %q, want %q", tc.name, l.Path, tc.path)
		}
		if !filepath.IsAbs(l.Path) {
			t.Fatalf("%s: path must be absolute, got %q", tc.name, l.Path)
		}
	}

	// 2. no env: PATH.
	t.Setenv("TETHER_CLI_BIN", "")
	t.Setenv("TETHER_AGENT_BIN", "")
	got = byName(resolveBinaries())
	for _, n := range whichBinaries {
		l := got[n]
		if !l.Found || l.Source != sourcePath {
			t.Fatalf("%s: got %+v, want source=path", n, l)
		}
		if filepath.Dir(l.Path) != pathDir {
			t.Fatalf("%s: path %q must come from the PATH dir", n, l.Path)
		}
	}

	// 3. nothing on PATH: install dir.
	t.Setenv("PATH", t.TempDir())
	got = byName(resolveBinaries())
	for _, n := range whichBinaries {
		l := got[n]
		if !l.Found || l.Source != sourceInstall || filepath.Dir(l.Path) != installDir {
			t.Fatalf("%s: got %+v, want source=install in %s", n, l, installDir)
		}
	}

	// 4. no install dir: desktop assets.
	stubBinarySources(t, nil, []string{assetsDir})
	got = byName(resolveBinaries())
	for _, n := range whichBinaries {
		l := got[n]
		if !l.Found || l.Source != sourceAssets || filepath.Dir(l.Path) != assetsDir {
			t.Fatalf("%s: got %+v, want source=assets in %s", n, l, assetsDir)
		}
	}

	// 5. nothing anywhere: reported as missing, never an error.
	stubBinarySources(t, nil, nil)
	got = byName(resolveBinaries())
	for _, n := range whichBinaries {
		l := got[n]
		if l.Found || l.Source != sourceMissing || l.Path != "" {
			t.Fatalf("%s: got %+v, want missing", n, l)
		}
	}
}

// TestWhichIgnoresCurrentDirectory keeps a stray binary next to the caller from
// masking a valid PATH entry: exec.LookPath prefers the cwd on Windows and then
// fails with exec.ErrDot, which used to drop the report to install/assets.
func TestWhichIgnoresCurrentDirectory(t *testing.T) {
	pathDir, cwd := t.TempDir(), t.TempDir()
	for _, n := range whichBinaries {
		writeFakeBinary(t, pathDir, n)
		writeFakeBinary(t, cwd, n)
	}
	stubBinarySources(t, nil, nil)
	t.Setenv("TETHER_CLI_BIN", "")
	t.Setenv("TETHER_AGENT_BIN", "")
	t.Setenv("PATH", pathDir)

	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatalf("chdir %s: %v", cwd, err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })

	got := byName(resolveBinaries())
	for _, n := range whichBinaries {
		l := got[n]
		if !l.Found || l.Source != sourcePath || filepath.Dir(l.Path) != pathDir {
			t.Fatalf("%s: got %+v, want source=path in %s", n, l, pathDir)
		}
	}
}

// TestWhichReportsThreeBinaries asserts the command shape: three entries,
// exit 0 even when nothing is installed (requirement 8.1).
func TestWhichReportsThreeBinaries(t *testing.T) {
	stubBinarySources(t, nil, nil)
	t.Setenv("TETHER_CLI_BIN", "")
	t.Setenv("TETHER_AGENT_BIN", "")
	t.Setenv("PATH", t.TempDir())

	var code int
	out := captureStdout(t, func() { code = runWhich(context.Background(), []string{"--json"}) })
	if code != ExitOK {
		t.Fatalf("which --json exit = %d, want %d", code, ExitOK)
	}
	var parsed struct {
		Order    []string    `json:"order"`
		Binaries []binaryLoc `json:"binaries"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("which --json must emit JSON: %v\n%s", err, out)
	}
	if len(parsed.Binaries) != 3 {
		t.Fatalf("which must report three binaries, got %d: %s", len(parsed.Binaries), out)
	}
	want := map[string]bool{"tether-control": false, "tether-control-daemon": false, "tether-agent": false}
	for _, b := range parsed.Binaries {
		if _, ok := want[b.Name]; !ok {
			t.Fatalf("unexpected binary %q", b.Name)
		}
		want[b.Name] = true
		if b.Source == "" {
			t.Fatalf("%s must report a source", b.Name)
		}
	}
	for n, seen := range want {
		if !seen {
			t.Fatalf("which must report %s", n)
		}
	}
	if strings.Join(parsed.Order, ">") != "env>path>install>assets" {
		t.Fatalf("order = %v", parsed.Order)
	}
}

// TestWhichRejectsPositionalArgs keeps the usage contract.
func TestWhichRejectsPositionalArgs(t *testing.T) {
	if code := runWhich(context.Background(), []string{"tether-agent"}); code != ExitUsage {
		t.Fatalf("positional arg must be a usage error, got %d", code)
	}
}

// TestBinarySourceSummary checks the doctor item: only the local control +
// daemon pair decides OK, the agent is informational.
func TestBinarySourceSummary(t *testing.T) {
	dir := t.TempDir()
	ctl := writeFakeBinary(t, dir, "tether-control")
	daemonBin := writeFakeBinary(t, dir, "tether-control-daemon")

	ok, detail := binarySourceSummary([]binaryLoc{
		{Name: "tether-control", Path: ctl, Source: sourcePath, Found: true},
		{Name: "tether-control-daemon", Path: daemonBin, Source: sourcePath, Found: true},
		{Name: "tether-agent", Source: sourceMissing},
	})
	if !ok {
		t.Fatalf("control+daemon present must be OK: %s", detail)
	}
	if !strings.Contains(detail, "tether-agent=missing") {
		t.Fatalf("detail must report the agent: %s", detail)
	}

	ok, detail = binarySourceSummary([]binaryLoc{
		{Name: "tether-control", Path: ctl, Source: sourcePath, Found: true},
		{Name: "tether-control-daemon", Source: sourceMissing},
		{Name: "tether-agent", Source: sourceMissing},
	})
	if ok {
		t.Fatalf("missing daemon must fail the check: %s", detail)
	}

	other := t.TempDir()
	ok, detail = binarySourceSummary([]binaryLoc{
		{Name: "tether-control", Path: ctl, Source: sourcePath, Found: true},
		{Name: "tether-control-daemon", Path: writeFakeBinary(t, other, "tether-control-daemon"), Source: sourcePath, Found: true},
		{Name: "tether-agent", Source: sourceMissing},
	})
	if !ok || !strings.Contains(detail, "must sit next to tether-control") {
		t.Fatalf("split directories must warn: ok=%v %s", ok, detail)
	}
}

// TestTargetDiscipline pins --target > TETHER_TARGET > unique session under
// multiple sessions (multi-session-desktop requirement 5.4). The flag and env
// branches short-circuit before any RPC, so a nil client is enough.
func TestTargetDiscipline(t *testing.T) {
	t.Setenv("TETHER_TARGET", "from-env")
	if got, code := resolveTarget(context.Background(), nil, "from-flag"); got != "from-flag" || code != ExitOK {
		t.Fatalf("--target must win over TETHER_TARGET: %q/%d", got, code)
	}
	if got, code := resolveTarget(context.Background(), nil, ""); got != "from-env" || code != ExitOK {
		t.Fatalf("TETHER_TARGET must apply when --target is absent: %q/%d", got, code)
	}

	one := []daemon.SessionInfo{{Name: "prod", SID: "aaaa1111bbbb2222"}}
	if got, code := pickTarget(one); got != "prod" || code != ExitOK {
		t.Fatalf("sole session must resolve implicitly: %q/%d", got, code)
	}
	if got, code := pickTarget(nil); got != "" || code != ExitEmptyPool {
		t.Fatalf("empty pool must exit %d: %q/%d", ExitEmptyPool, got, code)
	}
	two := []daemon.SessionInfo{
		{Name: "prod", SID: "aaaa1111bbbb2222"},
		{Name: "staging", SID: "cccc3333dddd4444"},
	}
	if got, code := pickTarget(two); got != "" || code != ExitAmbiguous {
		t.Fatalf("two sessions must require an explicit target: %q/%d", got, code)
	}
}

// TestFormatSessionsModeColumn asserts the mode column and the 长期 wording.
func TestFormatSessionsModeColumn(t *testing.T) {
	out := FormatSessions([]daemon.SessionInfo{
		{Name: "prod", SID: "aaaa1111bbbb2222", OS: "linux", Arch: "amd64", State: "ONLINE", TTLLeftS: 3600},
		{Name: "lab", SID: "cccc3333dddd4444", OS: "linux", Arch: "amd64", State: "ONLINE", Long: true, TTLLeftS: -1},
		{Name: "dead", SID: "eeee5555ffff6666", OS: "linux", Arch: "amd64", State: "OFFLINE", Invalid: true, InvalidReason: "session_not_found"},
	})
	if !strings.Contains(out, "MODE") {
		t.Fatalf("ls table must carry a MODE column:\n%s", out)
	}
	for _, want := range []string{"short", "3600s", "long", "长期", "invalid=session_not_found"} {
		if !strings.Contains(out, want) {
			t.Fatalf("ls table missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "eeee5555") {
		t.Fatalf("invalid session must stay listed:\n%s", out)
	}
}

// TestFormatCapsSessionMode asserts the human manifest reports the mode.
func TestFormatCapsSessionMode(t *testing.T) {
	long := FormatCaps(capsWithLong(true))
	if !strings.Contains(long, "长期") || !strings.Contains(long, "no expiry") {
		t.Fatalf("long manifest must say 长期 / no expiry:\n%s", long)
	}
	short := FormatCaps(capsWithLong(false))
	if strings.Contains(short, "长期") {
		t.Fatalf("short manifest must not claim 长期:\n%s", short)
	}
	if !strings.Contains(short, "3600s") {
		t.Fatalf("short manifest must keep the ttl countdown:\n%s", short)
	}
}
