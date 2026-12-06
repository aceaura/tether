package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/config"
)

// Audit writes controller-side events to a 0600 file using the same line
// shape as agentcore.Audit (RFC3339 timestamp, verb, key=value pairs), so a
// single log view renders both ends of a session.
type Audit struct {
	mu sync.Mutex
	f  *os.File
}

// NewAudit opens path append-only with 0600, creating the parent directory.
func NewAudit(path string) (*Audit, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &Audit{f: f}, nil
}

// SessionAuditPath returns the per-session controller audit path derived from
// the session id: <home>/client-audit-<sid8>.log (multi-session-desktop
// requirement 5.1). Every control session gets its own file so concurrently
// paired sessions never interleave; daemon-level events keep using
// config.ClientAuditPath().
func SessionAuditPath(sid string) string {
	handle := sid
	if len(handle) > HandleLen {
		handle = handle[:HandleLen]
	}
	if handle == "" {
		handle = "unknown"
	}
	return filepath.Join(config.Home(), "client-audit-"+handle+".log")
}

// Logf is nil-safe: sessions built without an audit (tests, embedded use)
// simply produce no controller log. It is also safe after Close: the file
// handle is dropped under the same mutex, so late writes are silent no-ops
// instead of writes to a closed descriptor.
func (a *Audit) Logf(format string, args ...any) {
	if a == nil {
		return
	}
	line := time.Now().Format(time.RFC3339) + " " + fmt.Sprintf(format, args...)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		return
	}
	fmt.Fprintln(a.f, line)
}

func (a *Audit) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		return nil
	}
	f := a.f
	a.f = nil
	return f.Close()
}
