// Package config resolves tether configuration and the fixed filesystem paths.
package config

import (
	"os"
	"path/filepath"
)

// Home returns the data root: TETHER_HOME when set, otherwise ~/.tether.
// Tests redirect the whole tree through TETHER_HOME.
func Home() string {
	if h := os.Getenv("TETHER_HOME"); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".tether"
	}
	return filepath.Join(home, ".tether")
}

func ConfigPath() string    { return filepath.Join(Home(), "config") }
func AuditPath() string     { return filepath.Join(Home(), "audit.log") }
func SessionDir() string    { return filepath.Join(Home(), "sessions") }
func LockPath() string      { return filepath.Join(Home(), "tetherd.lock") }
func DaemonLogPath() string { return filepath.Join(Home(), "tetherd.log") }
