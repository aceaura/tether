package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestHomeRespectsEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TETHER_HOME", dir)
	if Home() != dir {
		t.Fatalf("Home() = %q, want %q", Home(), dir)
	}
	for name, p := range map[string]string{
		"ConfigPath":    ConfigPath(),
		"AuditPath":     AuditPath(),
		"SessionDir":    SessionDir(),
		"LockPath":      LockPath(),
		"DaemonLogPath": DaemonLogPath(),
	} {
		if !strings.HasPrefix(p, dir+string(filepath.Separator)) {
			t.Errorf("%s = %q, not under TETHER_HOME %q", name, p, dir)
		}
	}
}

func TestPathsStable(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	for _, f := range []func() string{Home, ConfigPath, AuditPath, SessionDir, LockPath, DaemonLogPath} {
		if f() != f() {
			t.Errorf("path function returned different values on repeated calls")
		}
	}
}
