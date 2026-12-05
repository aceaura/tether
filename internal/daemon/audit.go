package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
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

// Logf is nil-safe: sessions built without an audit (tests, embedded use)
// simply produce no controller log.
func (a *Audit) Logf(format string, args ...any) {
	if a == nil || a.f == nil {
		return
	}
	line := time.Now().Format(time.RFC3339) + " " + fmt.Sprintf(format, args...)
	a.mu.Lock()
	defer a.mu.Unlock()
	fmt.Fprintln(a.f, line)
}

func (a *Audit) Close() error {
	if a == nil || a.f == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.f.Close()
}
