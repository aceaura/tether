package caps

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestParseSemver(t *testing.T) {
	cases := []struct {
		line         string
		major, minor int
	}{
		{"GNU bash, version 5.2.15(1)-release", 5, 2},
		{"bash 3.2.57(1)", 3, 2},
		{"7.4.6", 7, 4},
		{"total garbage without numbers", 0, 0},
	}
	for _, c := range cases {
		major, minor := parseSemver(c.line)
		if major != c.major || minor != c.minor {
			t.Errorf("parseSemver(%q) = (%d,%d), want (%d,%d)", c.line, major, minor, c.major, c.minor)
		}
	}
}

func TestDisambiguate(t *testing.T) {
	cases := []struct{ name, path, want string }{
		{"bash", `C:\Program Files\Git\bin\bash.exe`, "bash-git"},
		{"bash", `C:\msys64\usr\bin\bash.exe`, "bash-msys"},
		{"bash", `C:\cygwin64\bin\bash.exe`, "bash-cygwin"},
	}
	for _, c := range cases {
		if got := disambiguate(c.name, c.path); got != c.want {
			t.Errorf("disambiguate(%q, %q) = %q, want %q", c.name, c.path, got, c.want)
		}
	}
}

func TestMarkRecommendedUnix(t *testing.T) {
	// bash 3.2 + zsh 5.9 -> zsh wins.
	shells := []Shell{
		{Name: "bash", Family: FamilyPOSIX, Major: 3, Minor: 2},
		{Name: "zsh", Family: FamilyPOSIX, Major: 5, Minor: 9},
	}
	markRecommendedFor(shells, "linux")
	if !shells[1].Recommended || shells[0].Recommended {
		t.Fatalf("bash 3.2 + zsh: want zsh recommended, got %+v", shells)
	}
	// bash 5.2 present -> bash wins; exactly one Recommended.
	shells = []Shell{
		{Name: "bash", Family: FamilyPOSIX, Major: 5, Minor: 2},
		{Name: "zsh", Family: FamilyPOSIX, Major: 5, Minor: 9},
		{Name: "sh", Family: FamilyPOSIX},
	}
	markRecommendedFor(shells, "linux")
	if !shells[0].Recommended {
		t.Fatalf("bash 5.2 present: want bash recommended, got %+v", shells)
	}
	n := 0
	for _, s := range shells {
		if s.Recommended {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want exactly 1 recommended, got %d", n)
	}
}

func TestMarkRecommendedWindows(t *testing.T) {
	shells := []Shell{
		{Name: "powershell", Family: FamilyPowerShell, Major: 5, Minor: 1},
		{Name: "pwsh", Family: FamilyPowerShell, Major: 7, Minor: 4},
	}
	markRecommendedFor(shells, "windows")
	if !shells[1].Recommended || shells[0].Recommended {
		t.Fatalf("pwsh + powershell: want pwsh recommended, got %+v", shells)
	}
	shells = []Shell{{Name: "cmd", Family: FamilyCmd}}
	markRecommendedFor(shells, "windows")
	if !shells[0].Recommended {
		t.Fatalf("only cmd: want cmd recommended, got %+v", shells)
	}
}

func TestNeverRecommendFish(t *testing.T) {
	shells := []Shell{
		{Name: "fish", Family: FamilyFish, Major: 3, Minor: 7},
		{Name: "sh", Family: FamilyPOSIX},
	}
	markRecommendedFor(shells, "linux")
	if shells[0].Recommended || !shells[1].Recommended {
		t.Fatalf("fish + sh: want sh recommended, got %+v", shells)
	}
	// csh and nu must never be recommended either, on any platform.
	for _, goos := range []string{"linux", "windows"} {
		shells := []Shell{
			{Name: "fish", Family: FamilyFish},
			{Name: "tcsh", Family: FamilyCsh},
			{Name: "nu", Family: FamilyNu},
		}
		markRecommendedFor(shells, goos)
		for _, s := range shells {
			if s.Recommended {
				t.Fatalf("%s: %s must never be recommended", goos, s.Name)
			}
		}
	}
}

func TestShellNamesUnique(t *testing.T) {
	paths := []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\msys64\usr\bin\bash.exe`,
		`C:\cygwin64\bin\bash.exe`,
	}
	names := assignShellNames("bash", paths)
	if len(names) != len(paths) {
		t.Fatalf("got %d names for %d paths", len(names), len(paths))
	}
	if names[0] != "bash" {
		t.Errorf("first hit must keep the original name, got %q", names[0])
	}
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[i] == names[j] {
				t.Errorf("names not unique: %v", names)
			}
		}
	}
}

// utf16leBOM encodes s as UTF-16LE with a leading BOM, exactly like wsl.exe.
func utf16leBOM(s string) []byte {
	b := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return b
}

func TestWSLDecodeUTF16(t *testing.T) {
	got := parseWSLList(utf16leBOM("Ubuntu\r\nDebian\r\n"))
	want := []string{"Ubuntu", "Debian"}
	if len(got) != len(want) {
		t.Fatalf("parseWSLList = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("parseWSLList = %v, want %v", got, want)
		}
	}
	// Also verify the raw decoder strips the BOM and NUL-free output.
	if s := decodeUTF16LE(utf16leBOM("Ubuntu")); s != "Ubuntu" {
		t.Fatalf("decodeUTF16LE = %q, want %q", s, "Ubuntu")
	}
}

func TestProbeBudget(t *testing.T) {
	// A command that never returns: Probe must still finish well within
	// the 10s total budget and report the item with an empty Version plus
	// a warning (requirement 4.5).
	block := make(chan struct{})
	defer close(block)
	opt := Options{
		TotalBudget: 300 * time.Millisecond,
		ItemTimeout: 80 * time.Millisecond,
		LookPath: func(name string) (string, error) {
			if strings.Contains(name, "bash") {
				return "/fake/bin/bash", nil
			}
			return "", exec.ErrNotFound
		},
		RunCommand: func(ctx context.Context, path string, args []string) (string, error) {
			<-block // ignores ctx on purpose
			return "", nil
		},
	}
	start := time.Now()
	c := Probe(context.Background(), opt)
	elapsed := time.Since(start)
	if elapsed >= 10*time.Second {
		t.Fatalf("Probe took %s, must return within the 10s budget", elapsed)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("Probe took %s, injected short budget was not honored", elapsed)
	}
	s, ok := c.ShellByName("bash")
	if !ok {
		t.Fatalf("injected bash not found in manifest: %+v", c.Shells)
	}
	if s.Version != "" {
		t.Fatalf("timed-out item must have empty Version, got %q", s.Version)
	}
	if len(c.ProbeWarnings) == 0 {
		t.Fatal("timed-out item must produce a ProbeWarnings entry")
	}
	found := false
	for _, w := range c.ProbeWarnings {
		if strings.Contains(w, "bash") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings must mention the timed-out shell: %v", c.ProbeWarnings)
	}
}

func TestProbeNeverPanics(t *testing.T) {
	t.Setenv("PATH", "")
	c := Probe(context.Background(), Options{
		TotalBudget: 2 * time.Second,
		ItemTimeout: 200 * time.Millisecond,
	})
	if c.OS != runtime.GOOS || c.Arch != runtime.GOARCH {
		t.Fatalf("bad OS/Arch: %q/%q", c.OS, c.Arch)
	}
	if c.User == "" || c.PathSep == "" {
		t.Fatalf("manifest must stay usable with empty PATH: %+v", c)
	}
	// No shell may be found; that must be a clean result, not a panic.
	_ = c.ShellNames()
	if _, ok := c.ShellByName("nonexistent"); ok {
		t.Fatal("ShellByName found a nonexistent shell")
	}
}

func TestShellDefaultAlwaysSet(t *testing.T) {
	c := Probe(context.Background(), Options{ItemTimeout: 1500 * time.Millisecond})
	if c.ShellDefault == "" {
		t.Fatalf("ShellDefault must never be empty on %s", runtime.GOOS)
	}
	if len(c.Shells) > 0 {
		if _, ok := c.ShellByName(c.ShellDefault); !ok {
			t.Fatalf("ShellDefault %q not present in shells %v", c.ShellDefault, c.ShellNames())
		}
	}
	if runtime.GOOS == "windows" && c.Codepage == 0 {
		t.Fatal("Windows codepage must be probed")
	}
	if runtime.GOOS != "windows" && c.Codepage != 0 {
		t.Fatalf("Unix codepage must be 0, got %d", c.Codepage)
	}
}

func TestFamilyClassification(t *testing.T) {
	byName := map[string]Family{}
	for _, c := range unixCandidates {
		byName[c.Name] = c.Family
	}
	for _, c := range windowsCandidates {
		byName[c.Name] = c.Family
	}
	cases := map[string]Family{
		"fish":    FamilyFish,
		"tcsh":    FamilyCsh,
		"busybox": FamilyBusybox,
		"nu":      FamilyNu,
	}
	for name, want := range cases {
		got, ok := byName[name]
		if !ok {
			t.Fatalf("candidate %q missing from tables", name)
		}
		if got != want {
			t.Errorf("%s family = %q, want %q", name, got, want)
		}
		if got == FamilyPOSIX {
			t.Errorf("%s must not be classified as posix (requirement 4A.3)", name)
		}
	}
}
