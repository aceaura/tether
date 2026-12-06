package main

import (
	"errors"
	"flag"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/config"
)

func TestParseFlagsDefaults(t *testing.T) {
	got, err := parseFlags([]string{"-relay", "wss://example.com/ws"}, config.File{})
	if err != nil {
		t.Fatal(err)
	}
	if got.mode != "auto" || got.ttl != 2*time.Hour || got.idle != 15*time.Minute {
		t.Fatalf("defaults wrong: %+v", got)
	}
}

func TestParseFlagsMode(t *testing.T) {
	f := config.File{"TETHER_RELAY_URL": "wss://cfg.example.com/ws", "TETHER_MODE": "shell"}
	got, err := parseFlags(nil, f)
	if err != nil || got.mode != "shell" {
		t.Fatalf("TETHER_MODE fallback: %+v %v", got, err)
	}
	got, err = parseFlags([]string{"-mode", "gui"}, f)
	if err != nil || got.mode != "gui" {
		t.Fatalf("-mode override: %+v %v", got, err)
	}
}

func TestParseFlagsConfigFallback(t *testing.T) {
	f := config.File{
		"TETHER_RELAY_URL":    "wss://cfg.example.com/ws",
		"TETHER_TTL":          "30m",
		"TETHER_IDLE_TIMEOUT": "5m",
	}
	got, err := parseFlags(nil, f)
	if err != nil {
		t.Fatal(err)
	}
	if got.relay != f["TETHER_RELAY_URL"] ||
		got.ttl != 30*time.Minute || got.idle != 5*time.Minute {
		t.Fatalf("config fallback wrong: %+v", got)
	}
	// Explicit flags must win over config.
	got, err = parseFlags([]string{"-ttl", "1h"}, f)
	if err != nil {
		t.Fatal(err)
	}
	if got.ttl != time.Hour {
		t.Fatalf("flag override wrong: %+v", got)
	}
}

func TestParseFlagsRejects(t *testing.T) {
	cases := [][]string{
		nil,
		{"-relay", "wss://x.example.com/ws", "positional"},
		{"-relay", "wss://x.example.com/ws", "-ttl", "0"},
		{"-relay", "http://x.example.com"},
		{"-relay", "wss://x.example.com/ws", "-mode", "yolo"},
	}
	for _, args := range cases {
		if _, err := parseFlags(args, config.File{}); err == nil {
			t.Errorf("parseFlags(%v) accepted, want error", args)
		}
	}
}

func TestParseFlagsVersion(t *testing.T) {
	got, err := parseFlags([]string{"-v"}, config.File{})
	if err != nil || !got.version {
		t.Fatalf("-v must succeed without -relay: %+v %v", got, err)
	}
}

func TestParseFlagsNameFallback(t *testing.T) {
	f := config.File{"TETHER_RELAY_URL": "wss://cfg.example.com/ws", "TETHER_NAME": "lab"}
	got, err := parseFlags(nil, f)
	if err != nil || got.name != "lab" {
		t.Fatalf("TETHER_NAME fallback: %+v %v", got, err)
	}
	got, err = parseFlags([]string{"-name", "desk"}, f)
	if err != nil || got.name != "desk" {
		t.Fatalf("-name override: %+v %v", got, err)
	}
	got, err = parseFlags([]string{"-relay", "wss://x.example.com/ws"}, config.File{})
	if err != nil || got.name != "" {
		t.Fatalf("default -name must stay empty (hostname fallback): %+v %v", got, err)
	}
}

func TestParseFlagsHelp(t *testing.T) {
	for _, arg := range []string{"-h", "-help"} {
		if _, err := parseFlags([]string{arg}, config.File{}); !errors.Is(err, flag.ErrHelp) {
			t.Errorf("parseFlags(%q) = %v, want flag.ErrHelp", arg, err)
		}
	}
}

// -long defaults to off and can be turned on by flag or TETHER_LONG.
func TestParseFlagsLong(t *testing.T) {
	got, err := parseFlags([]string{"-relay", "wss://x.example.com/ws"}, config.File{})
	if err != nil || got.long {
		t.Fatalf("default -long must be false: %+v %v", got, err)
	}
	got, err = parseFlags([]string{"-relay", "wss://x.example.com/ws", "-long"}, config.File{})
	if err != nil || !got.long {
		t.Fatalf("-long flag: %+v %v", got, err)
	}
	f := config.File{"TETHER_RELAY_URL": "wss://cfg.example.com/ws", "TETHER_LONG": "true"}
	got, err = parseFlags(nil, f)
	if err != nil || !got.long {
		t.Fatalf("TETHER_LONG fallback: %+v %v", got, err)
	}
	// An explicit flag wins over the environment.
	got, err = parseFlags([]string{"-long=false"}, f)
	if err != nil || got.long {
		t.Fatalf("-long=false must override TETHER_LONG: %+v %v", got, err)
	}
	// -h keeps working even with a malformed TETHER_LONG.
	bad := config.File{"TETHER_LONG": "maybe"}
	if _, err := parseFlags([]string{"-h"}, bad); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h with malformed TETHER_LONG = %v, want flag.ErrHelp", err)
	}
	if _, err := parseFlags([]string{"-relay", "wss://x.example.com/ws"}, bad); err == nil {
		t.Fatal("malformed TETHER_LONG accepted, want error")
	}
}

// -ttl / -idle keep their positive-value contract in long mode.
func TestParseFlagsLongStillValidatesDurations(t *testing.T) {
	for _, args := range [][]string{
		{"-relay", "wss://x.example.com/ws", "-long", "-ttl", "0"},
		{"-relay", "wss://x.example.com/ws", "-long", "-idle", "-1m"},
	} {
		if _, err := parseFlags(args, config.File{}); err == nil {
			t.Errorf("parseFlags(%v) accepted, want error", args)
		}
	}
}

// The permission flags are gone: each must be reported as an unknown flag by
// the flag package, which main.go turns into exit code 2.
func TestParseFlagsRejectsRemovedFlags(t *testing.T) {
	for _, arg := range []string{"-policy", "-confirm-stdio", "-elevate"} {
		args := []string{"-relay", "wss://x.example.com/ws", arg}
		if arg == "-policy" {
			args = append(args, "auto")
		}
		if _, err := parseFlags(args, config.File{}); err == nil {
			t.Errorf("parseFlags(%v) accepted, want unknown-flag error", args)
		}
	}
}
