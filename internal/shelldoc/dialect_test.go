package shelldoc

import (
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/caps"
)

func TestForAllFamilies(t *testing.T) {
	families := []caps.Family{
		caps.FamilyPOSIX, caps.FamilyPowerShell, caps.FamilyCmd,
		caps.FamilyFish, caps.FamilyNu, caps.FamilyBusybox, caps.FamilyCsh,
	}
	for _, f := range families {
		d, ok := For(f)
		if !ok {
			t.Fatalf("family %q has no dialect entry", f)
		}
		if d.Family != f {
			t.Errorf("For(%q).Family = %q", f, d.Family)
		}
		if d.Chain == "" || d.EnvRef == "" || d.ExitCodeVar == "" {
			t.Errorf("family %q: Chain/EnvRef/ExitCodeVar must be non-empty: %+v", f, d)
		}
	}
}

func TestForUnknownFamily(t *testing.T) {
	if _, ok := For(caps.Family("klingon")); ok {
		t.Fatal("unknown family must return false")
	}
	notes := VersionNotes(caps.Shell{Name: "x", Family: caps.Family("klingon")})
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, "\n"), "--shell") {
		t.Fatalf("unknown family must hint explicit --shell verification, got %v", notes)
	}
}

func TestVersionNotesBash32(t *testing.T) {
	s := caps.Shell{Name: "bash", Family: caps.FamilyPOSIX, Major: 3, Minor: 2}
	notes := strings.Join(VersionNotes(s), "\n")
	if !strings.Contains(notes, "declare -A") {
		t.Fatalf("bash 3.2 notes must mention declare -A, got %q", notes)
	}
	// bash 5 must not carry the 3.x trap note.
	s.Major = 5
	if n := VersionNotes(s); len(n) != 0 {
		t.Fatalf("bash 5.x should have no version trap notes, got %v", n)
	}
}

func TestVersionNotesPowerShell51(t *testing.T) {
	s := caps.Shell{Name: "powershell", Family: caps.FamilyPowerShell, Major: 5, Minor: 1}
	notes := strings.Join(VersionNotes(s), "\n")
	if !strings.Contains(notes, "&&") {
		t.Fatalf("powershell 5.1 notes must mention &&, got %q", notes)
	}
	s.Major = 7
	if n := VersionNotes(s); len(n) != 0 {
		t.Fatalf("pwsh 7 should have no 5.1 trap notes, got %v", n)
	}
}

func TestVersionNotesFish(t *testing.T) {
	for _, f := range []caps.Family{caps.FamilyFish, caps.FamilyCsh} {
		s := caps.Shell{Name: string(f), Family: f}
		notes := strings.Join(VersionNotes(s), "\n")
		if !strings.Contains(notes, "非 POSIX") {
			t.Fatalf("%s notes must mention 非 POSIX, got %q", f, notes)
		}
	}
}

func TestRenderOnlyPresentFamilies(t *testing.T) {
	shells := []caps.Shell{
		{Name: "bash", Family: caps.FamilyPOSIX, Major: 5, Minor: 2},
		{Name: "sh", Family: caps.FamilyPOSIX},
	}
	out := Render(shells)
	if !strings.Contains(out, "posix") {
		t.Fatalf("render must include the present posix family:\n%s", out)
	}
	if strings.Contains(out, "powershell") || strings.Contains(out, "PowerShell") {
		t.Fatalf("render must not include absent families:\n%s", out)
	}
	if strings.Contains(out, "[cmd]") || strings.Contains(out, "[fish]") || strings.Contains(out, "[nu]") {
		t.Fatalf("render must not include absent families:\n%s", out)
	}
}
