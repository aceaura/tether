package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/daemon"
)

func TestHelpRequested(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"-h"}, true},
		{[]string{"-help"}, true},
		{[]string{"--help"}, true},
		{[]string{"--target", "c1", "-h"}, true},
		{[]string{"--", "-h"}, false},
		{[]string{"--", "echo", "-h"}, false},
		{[]string{"--target", "c1"}, false},
		{nil, false},
	}
	for _, tc := range cases {
		fs := flag.NewFlagSet("probe", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		if got := helpRequested(fs, tc.args); got != tc.want {
			t.Errorf("helpRequested(%q)=%v want %v", tc.args, got, tc.want)
		}
	}
}

func TestFlagParseExit(t *testing.T) {
	if got := flagParseExit(flag.ErrHelp); got != ExitOK {
		t.Errorf("ErrHelp code=%d want %d", got, ExitOK)
	}
	if got := flagParseExit(errors.New("unknown flag")); got != ExitUsage {
		t.Errorf("parse error code=%d want %d", got, ExitUsage)
	}
}

// swapEnsureSeams replaces every daemon-entry seam with a counter so a test can
// prove a code path never reached the daemon.
func swapEnsureSeams(t *testing.T) *int {
	t.Helper()
	ensures := 0
	stub := func(context.Context) (*daemon.Client, int) {
		ensures++
		return nil, ExitDaemon
	}
	oe, oi, oscreen := ensureClient, inputEnsure, screenEnsure
	ensureClient, inputEnsure, screenEnsure = stub, stub, stub
	t.Cleanup(func() { ensureClient, inputEnsure, screenEnsure = oe, oi, oscreen })
	return &ensures
}

func silenceStderr(t *testing.T) {
	t.Helper()
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = devnull
	t.Cleanup(func() {
		os.Stderr = old
		_ = devnull.Close()
	})
}

// TestSubcommandHelpNeverRunsTheCommand locks in the help semantics: every
// subcommand prints its flags and exits 0 without doing any work — `doctor -h`
// used to run the whole self-check and `daemon-stop -h` would have stopped the
// daemon.
func TestSubcommandHelpNeverRunsTheCommand(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	ensures := swapEnsureSeams(t)
	silenceStderr(t)

	ctx := context.Background()
	cases := []struct {
		name string
		args []string
		run  func([]string) int
	}{
		{"connect", []string{"-h"}, func(a []string) int { return runConnect(ctx, a) }},
		{"ls", []string{"-h"}, func(a []string) int { return runLs(ctx, a) }},
		{"info", []string{"-h"}, func(a []string) int { return runInfo(ctx, a) }},
		{"status", []string{"-h"}, func(a []string) int { return runStatus(ctx, a) }},
		{"exec", []string{"-h"}, func(a []string) int { return runExec(ctx, a) }},
		{"exec before separator", []string{"-h", "--", "echo", "hi"}, func(a []string) int { return runExec(ctx, a) }},
		{"input", []string{"-h"}, func(a []string) int { return runInput(ctx, a) }},
		{"screen", []string{"-h"}, func(a []string) int { return runScreen(ctx, a) }},
		{"disconnect", []string{"-h"}, func(a []string) int { return runDisconnect(ctx, a) }},
		{"hold", []string{"-h"}, func(a []string) int { return runHold(ctx, a) }},
		{"release", []string{"-h"}, func(a []string) int { return runRelease(ctx, a) }},
		{"doctor", []string{"-h"}, func(a []string) int { return runDoctor(ctx, a) }},
		{"which", []string{"-h"}, func(a []string) int { return runWhich(ctx, a) }},
		{"daemon-stop", []string{"-h"}, func(a []string) int { return runDaemonStop(ctx, a) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := *ensures
			out := captureStdout(t, func() {
				if code := tc.run(tc.args); code != ExitOK {
					t.Errorf("%s %v code=%d want %d", tc.name, tc.args, code, ExitOK)
				}
			})
			if *ensures != before {
				t.Errorf("%s %v contacted the daemon", tc.name, tc.args)
			}
			if strings.Contains(out, "[OK]") || strings.Contains(out, "[FAIL]") {
				t.Errorf("%s %v ran diagnostics: %s", tc.name, tc.args, out)
			}
		})
	}
}

func TestDaemonHelpDoesNotStartTheDaemon(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	silenceStderr(t)
	done := make(chan int, 1)
	go func() { done <- runDaemon([]string{"-h"}) }()
	select {
	case code := <-done:
		if code != ExitOK {
			t.Fatalf("daemon -h code=%d want %d", code, ExitOK)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("daemon -h started the daemon instead of printing usage")
	}
}

func TestUnknownFlagStaysUsageError(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	ensures := swapEnsureSeams(t)
	silenceStderr(t)

	ctx := context.Background()
	cases := []struct {
		name string
		run  func() int
	}{
		{"ls", func() int { return runLs(ctx, []string{"--nope"}) }},
		{"doctor", func() int { return runDoctor(ctx, []string{"--nope"}) }},
		{"exec", func() int { return runExec(ctx, []string{"--nope", "--", "echo", "hi"}) }},
		{"which", func() int { return runWhich(ctx, []string{"--nope"}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code := tc.run(); code != ExitUsage {
				t.Errorf("%s unknown flag code=%d want %d", tc.name, code, ExitUsage)
			}
		})
	}
	if *ensures != 0 {
		t.Errorf("a flag error reached the daemon %d time(s)", *ensures)
	}
}

// The "--" separator protects the remote command: a -h after it belongs to the
// remote shell, not to tether-control.
func TestRemoteDashHIsNotHelp(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	ensures := swapEnsureSeams(t)
	silenceStderr(t)

	if code := runExec(context.Background(), []string{"--", "-h"}); code != ExitDaemon {
		t.Fatalf("exec -- -h code=%d want the stubbed daemon exit %d", code, ExitDaemon)
	}
	if *ensures != 1 {
		t.Fatalf("exec -- -h must reach the daemon, ensures=%d", *ensures)
	}
}
