package main

import (
	"testing"
	"time"

	"github.com/aceaura/tether/internal/config"
)

func TestParseFlagsDefaults(t *testing.T) {
	got, err := parseFlags([]string{"-relay", "wss://example.com/ws"}, config.File{})
	if err != nil {
		t.Fatal(err)
	}
	if got.policy != "auto" || got.mode != "auto" || got.ttl != 2*time.Hour || got.idle != 15*time.Minute {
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
		"TETHER_POLICY":       "auto",
		"TETHER_TTL":          "30m",
		"TETHER_IDLE_TIMEOUT": "5m",
	}
	got, err := parseFlags(nil, f)
	if err != nil {
		t.Fatal(err)
	}
	if got.relay != f["TETHER_RELAY_URL"] || got.policy != "auto" ||
		got.ttl != 30*time.Minute || got.idle != 5*time.Minute {
		t.Fatalf("config fallback wrong: %+v", got)
	}
	// Explicit flags must win over config.
	got, err = parseFlags([]string{"-policy", "readonly", "-ttl", "1h"}, f)
	if err != nil {
		t.Fatal(err)
	}
	if got.policy != "readonly" || got.ttl != time.Hour {
		t.Fatalf("flag override wrong: %+v", got)
	}
}

func TestParseFlagsRejects(t *testing.T) {
	cases := [][]string{
		nil,
		{"-relay", "wss://x.example.com/ws", "-policy", "yolo"},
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
