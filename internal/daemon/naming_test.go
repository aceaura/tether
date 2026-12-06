package daemon

import (
	"strings"
	"testing"
)

func TestDeriveName(t *testing.T) {
	cases := map[string]string{
		"WIN-Lab 01.corp": "win-lab-01-corp",
		"":                "host",
		"___":             "host",
		"ProdWeb--01":     "prodweb-01",
	}
	for in, want := range cases {
		if got := DeriveName(in); got != want {
			t.Errorf("DeriveName(%q) = %q, want %q", in, got, want)
		}
	}
	long := DeriveName(strings.Repeat("a", 100))
	if len(long) > NameMaxLen {
		t.Errorf("long name not truncated: %d", len(long))
	}
}

func TestUniquify(t *testing.T) {
	taken := map[string]bool{"prod": true}
	got := Uniquify("prod", taken)
	if got != "prod-2" {
		t.Fatalf("got %q, want prod-2", got)
	}
	taken["prod-2"] = true
	if got := Uniquify("prod", taken); got != "prod-3" {
		t.Fatalf("got %q, want prod-3", got)
	}
	if got := Uniquify("fresh", taken); got != "fresh" {
		t.Fatalf("got %q, want fresh", got)
	}
}

func TestUniquifyStaysWithinNameMaxLen(t *testing.T) {
	base := strings.Repeat("a", NameMaxLen)
	taken := map[string]bool{base: true}
	got := Uniquify(base, taken)
	if got == base {
		t.Fatalf("taken base must be renamed, got %q", got)
	}
	if len(got) > NameMaxLen {
		t.Fatalf("generated alias %q is %d chars, over NameMaxLen %d", got, len(got), NameMaxLen)
	}
}
