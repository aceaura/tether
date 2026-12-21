package main

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/config"
)

func wizard(t *testing.T, f config.File, input string) (config.File, string, error) {
	t.Helper()
	var out bytes.Buffer
	got, err := runConfigWizard(strings.NewReader(input), &out, f)
	return got, out.String(), err
}

func TestWizardDefaults(t *testing.T) {
	got, _, err := wizard(t, config.File{}, "\n\n\n\n")
	if err != nil {
		t.Fatalf("wizard: %v", err)
	}
	if got["TETHER_RELAY_URL"] != defaultRelay {
		t.Errorf("relay = %q, want default %q", got["TETHER_RELAY_URL"], defaultRelay)
	}
	if got["TETHER_MODE"] != "auto" {
		t.Errorf("mode = %q, want auto", got["TETHER_MODE"])
	}
	if _, ok := got["TETHER_LONG"]; ok {
		t.Error("TETHER_LONG must stay unset by default")
	}
	if _, ok := got["TETHER_NAME"]; ok {
		t.Error("TETHER_NAME must stay unset by default")
	}
}

func TestWizardCustomAnswers(t *testing.T) {
	got, _, err := wizard(t, config.File{}, "wss://relay.example.com/ws\nshell\ny\nlab\n")
	if err != nil {
		t.Fatalf("wizard: %v", err)
	}
	want := config.File{
		"TETHER_RELAY_URL": "wss://relay.example.com/ws",
		"TETHER_MODE":      "shell",
		"TETHER_LONG":      "true",
		"TETHER_NAME":      "lab",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestWizardRejectsInvalidInput(t *testing.T) {
	got, out, err := wizard(t, config.File{}, "not-a-url\nwss://ok.example.com\nbad-mode\nshell\nn\n\n")
	if err != nil {
		t.Fatalf("wizard: %v", err)
	}
	if got["TETHER_RELAY_URL"] != "wss://ok.example.com" || got["TETHER_MODE"] != "shell" {
		t.Errorf("retry answers not applied: %+v", got)
	}
	if !strings.Contains(out, "invalid relay URL") || !strings.Contains(out, "invalid mode") {
		t.Errorf("validation feedback missing from output: %q", out)
	}
}

func TestWizardKeepsExistingValuesOnEnter(t *testing.T) {
	f := config.File{
		"TETHER_RELAY_URL": "wss://cfg.example.com/ws",
		"TETHER_TTL":       "4h",
		"TETHER_LONG":      "true",
		"TETHER_NAME":      "old",
	}
	got, _, err := wizard(t, f, "\n\n\n\n")
	if err != nil {
		t.Fatalf("wizard: %v", err)
	}
	if got["TETHER_RELAY_URL"] != "wss://cfg.example.com/ws" {
		t.Errorf("existing relay overwritten: %q", got["TETHER_RELAY_URL"])
	}
	if got["TETHER_TTL"] != "4h" {
		t.Error("unmanaged key TETHER_TTL must be preserved")
	}
	if got["TETHER_LONG"] != "true" || got["TETHER_NAME"] != "old" {
		t.Errorf("existing values lost: %+v", got)
	}
	if f["TETHER_RELAY_URL"] != "wss://cfg.example.com/ws" || len(f) != 4 {
		t.Errorf("input map mutated: %+v", f)
	}
}

func TestWizardDisablesLong(t *testing.T) {
	f := config.File{"TETHER_LONG": "true"}
	got, _, err := wizard(t, f, "\n\nn\n\n")
	if err != nil {
		t.Fatalf("wizard: %v", err)
	}
	if _, ok := got["TETHER_LONG"]; ok {
		t.Error("TETHER_LONG must be removed after answering n")
	}
}

func TestWizardAbortsOnClosedInput(t *testing.T) {
	if _, _, err := wizard(t, config.File{}, ""); err == nil {
		t.Fatal("empty (closed) input must abort the wizard")
	}
}

func TestSaveConfigRoundTrip(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	f := config.File{"TETHER_RELAY_URL": "wss://cfg.example.com/ws", "TETHER_MODE": "shell"}
	if err := saveConfig(f); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	got, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got["TETHER_RELAY_URL"] != f["TETHER_RELAY_URL"] || got["TETHER_MODE"] != "shell" {
		t.Errorf("round trip mismatch: %+v", got)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(config.Path())
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if perm := st.Mode().Perm(); perm != 0o600 {
			t.Errorf("config perm = %o, want 600", perm)
		}
	}
}

func TestParseFlagsRelayRequiredSentinel(t *testing.T) {
	_, err := parseFlags(nil, config.File{})
	if !errors.Is(err, errRelayRequired) {
		t.Fatalf("err = %v, want errRelayRequired", err)
	}
}
