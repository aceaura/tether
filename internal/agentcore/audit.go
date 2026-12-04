// Package agentcore assembles the remote-side agent: command handling,
// heartbeat, lifecycle and audit.
package agentcore

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/term"
)

// Audit writes structured events to both the terminal and a 0600 file.
type Audit struct {
	mu   sync.Mutex
	f    *os.File
	term io.Writer
}

// NewAudit opens path append-only with 0600. When the file cannot be opened
// it degrades to terminal-only output and returns a non-nil warning; the
// returned Audit is still usable and startup must not abort.
func NewAudit(path string) (*Audit, error) {
	a := &Audit{term: term.Out}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return a, fmt.Errorf("audit file unavailable (%v), logging to terminal only", err)
	}
	a.f = f
	return a, nil
}

func (a *Audit) Logf(format string, args ...any) {
	line := time.Now().Format(time.RFC3339) + " " + fmt.Sprintf(format, args...)
	a.mu.Lock()
	defer a.mu.Unlock()
	fmt.Fprintln(a.term, line)
	if a.f != nil {
		fmt.Fprintln(a.f, line)
	}
}

func (a *Audit) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f != nil {
		return a.f.Close()
	}
	return nil
}
