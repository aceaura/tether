package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/proto"
)

func TestFormatResultThreeSections(t *testing.T) {
	r := proto.Result{
		ExitCode: -1,
		Rejected: "dangerous command",
		Stdout:   "partial out",
		Stderr:   "some error",
	}
	got := FormatResult(r)
	for _, want := range []string{"[REJECTED", "partial out", "[stderr]", "some error", "[exit_code=-1]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("FormatResult missing %q in:\n%s", want, got)
		}
	}
	// A clean result still ends with the exit-code marker.
	clean := FormatResult(proto.Result{ExitCode: 0, Stdout: "hi"})
	if !strings.HasSuffix(clean, "[exit_code=0]") {
		t.Fatalf("clean result must end with [exit_code=0]: %q", clean)
	}
}

func TestFormatSessionsStableColumns(t *testing.T) {
	ss := []daemon.SessionInfo{
		{Name: "prod", SID: "aaaa1111bbbb2222", OS: "linux", Arch: "amd64", State: "ONLINE", TTLLeftS: 3600, QueueDepth: 0},
		{Name: "win", SID: "cccc3333dddd4444", OS: "windows", Arch: "amd64", State: "STALE", TTLLeftS: 120, QueueDepth: 2},
	}
	out := FormatSessions(ss)
	if !strings.Contains(out, "NAME") || !strings.Contains(out, "QUEUE") {
		t.Fatalf("missing header columns:\n%s", out)
	}
	if strings.Contains(out, "POLICY") {
		t.Fatalf("ls table must not carry a POLICY column:\n%s", out)
	}
	for _, n := range []string{"prod", "win"} {
		if !strings.Contains(out, n) {
			t.Fatalf("missing session %q:\n%s", n, out)
		}
	}
	// Stable: identical input renders identically, and the sid handle is the
	// first HandleLen chars.
	if FormatSessions(ss) != out {
		t.Fatal("FormatSessions is not deterministic")
	}
	if !strings.Contains(out, "aaaa1111") || strings.Contains(out, "aaaa1111bbbb2222") {
		t.Fatalf("sid should be shown as an %d-char handle:\n%s", daemon.HandleLen, out)
	}
}

func TestFormatSessionsHeldBy(t *testing.T) {
	ss := []daemon.SessionInfo{
		{Name: "prod", SID: "aaaa1111bbbb2222", OS: "linux", Arch: "amd64", State: "ONLINE", TTLLeftS: 3600},
		{Name: "win", SID: "cccc3333dddd4444", OS: "windows", Arch: "amd64", State: "ONLINE", TTLLeftS: 3600,
			HeldBy: "harness-A", HoldExpiresAt: "2026-01-01T00:00:00Z"},
	}
	out := FormatSessions(ss)
	if !strings.Contains(out, "held-by=harness-A") {
		t.Fatalf("held session must show held-by=<client>:\n%s", out)
	}
	// The unheld row keeps the MVP column shape (no held-by cell).
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.HasPrefix(line, "prod") && strings.Contains(line, "held-by=") {
			t.Fatalf("unheld session must not show held-by:\n%s", out)
		}
	}
	if FormatSessions(ss) != out {
		t.Fatal("FormatSessions is not deterministic")
	}
}

func TestExitCodeMapping(t *testing.T) {
	// Reserved CLI exit codes (requirement 6.6), each verified.
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"usage_empty", run(nil), ExitUsage},                                                               // 2
		{"usage_unknown", run([]string{"bogus"}), ExitUsage},                                               // 2
		{"empty_pool", exitCodeForError(&daemon.RPCError{Code: daemon.CodeNoSession}), ExitEmptyPool},      // 3
		{"ambiguous", exitCodeForError(&daemon.RPCError{Code: daemon.CodeAmbiguousTarget}), ExitAmbiguous}, // 4
		{"daemon", exitCodeForError(errors.New("daemon unreachable")), ExitDaemon},                         // 5
		{"config", exitCodeForError(&daemon.RPCError{Code: daemon.CodeConfig}), ExitConfig},                // 6
		{"rejected", execExitCode(proto.Result{Rejected: "no"}, nil), ExitRejected},                        // 7
		{"offline", exitCodeForError(&daemon.RPCError{Code: daemon.CodeOffline}), ExitOffline},             // 8
		{"bad_ticket", exitCodeForError(&daemon.RPCError{Code: "bad_ticket"}), ExitOffline},                // 8
		{"busy", exitCodeForError(&daemon.RPCError{Code: daemon.CodeBusy}), ExitBusy},                      // 9
		{"queue_full", exitCodeForError(&daemon.RPCError{Code: daemon.CodeQueueFull}), ExitBusy},           // 9
		{"held", exitCodeForError(&daemon.RPCError{Code: daemon.CodeHeld}), ExitBusy},                      // 9 (design §9.7)
		{"remote_zero", execExitCode(proto.Result{ExitCode: 0}, nil), 0},
		{"remote_passthrough", execExitCode(proto.Result{ExitCode: 42}, nil), 42},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}
