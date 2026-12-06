package daemon

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// ErrNoSession means the pool is empty or the target matched nothing.
var ErrNoSession = errors.New("no_session: no matching session (run 'tether-control connect <code>')")

// ErrAmbiguousTarget means several sessions match and none was chosen.
var ErrAmbiguousTarget = errors.New("ambiguous_target: multiple sessions match; specify --target")

// SessionInfo is the per-session summary exposed by ls/connect/status
// (design §9.4).
type SessionInfo struct {
	Name             string `json:"name"`
	SID              string `json:"sid"`
	OS               string `json:"os"`
	Arch             string `json:"arch"`
	Mode             string `json:"mode,omitempty"` // gui | shell
	Long             bool   `json:"long"`           // long-lived session: no TTL / idle expiry (requirement 3.7, 5.2)
	State            string `json:"state"`          // ONLINE | STALE | OFFLINE
	Invalid          bool   `json:"invalid"`        // relay no longer holds the session record; re-pair required (requirement 5.3)
	InvalidReason    string `json:"invalid_reason,omitempty"`
	ShellDefault     string `json:"shell_default"`
	ShellRecommended string `json:"shell_recommended"`
	TTLLeftS         int64  `json:"ttl_left_sec"` // -1 for a long-lived session (no expiry)
	QueueDepth       int    `json:"queue_depth"`
	CreatedAt        int64  `json:"created_at"`
	HeldBy           string `json:"held_by,omitempty"`         // exclusive-hold owner (design §9.7)
	HoldExpiresAt    string `json:"hold_expires_at,omitempty"` // RFC3339; empty when not held
}

// Pool holds all active sessions for this user, keyed by unique local alias.
// Sessions are never dropped implicitly: a session whose relay record is gone
// stays in the pool flagged Invalid (requirement 5.3) until an explicit
// disconnect / release removes it.
type Pool struct {
	mu       sync.Mutex
	sessions map[string]*Session
}

// NewPool constructs an empty session pool.
func NewPool() *Pool {
	return &Pool{sessions: make(map[string]*Session)}
}

// Add assigns a unique alias to s and inserts it into the pool, returning the
// final name (design §9.4). The base name comes from s.name. Existing sid
// handles count as taken, so a new alias can never shadow the fallback handle
// of a session already in the pool.
func (p *Pool) Add(s *Session) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	taken := make(map[string]bool, len(p.sessions)*2)
	for n, existing := range p.sessions {
		taken[n] = true
		if h := sidHandle(existing.sid); h != "" {
			taken[h] = true
		}
	}
	base := s.name
	if base == "" {
		base = "host"
	}
	name := Uniquify(base, taken)
	s.name = name
	p.sessions[name] = s
	return name, nil
}

// Resolve finds a session by alias or by the first HandleLen chars of its sid.
// An empty target resolves the sole session, or fails with ErrNoSession (empty
// pool) / ErrAmbiguousTarget (several). The CLI applies the --target >
// TETHER_TARGET > unique-session priority before calling this.
//
// An alias wins over a sid handle, except when the same string is also the sid
// handle of a DIFFERENT session: then neither may be picked silently, because
// the sid handle would stop working and the wrong machine could be targeted.
func (p *Pool) Resolve(target string) (*Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sessions) == 0 {
		return nil, ErrNoSession
	}
	if target == "" {
		if len(p.sessions) == 1 {
			for _, s := range p.sessions {
				return s, nil
			}
		}
		return nil, ambiguous(p.names())
	}
	alias, isAlias := p.sessions[target]
	var matches []*Session
	for _, s := range p.sessions {
		if strings.HasPrefix(s.sid, target) {
			matches = append(matches, s)
		}
	}
	if isAlias {
		var clash []string
		for _, s := range matches {
			if s != alias {
				clash = append(clash, s.name)
			}
		}
		if len(clash) > 0 {
			return nil, ambiguous(append(clash, alias.name))
		}
		return alias, nil
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("%w: %q", ErrNoSession, target)
	case 1:
		return matches[0], nil
	default:
		names := make([]string, 0, len(matches))
		for _, s := range matches {
			names = append(names, s.name)
		}
		return nil, ambiguous(names)
	}
}

func ambiguous(names []string) error {
	sort.Strings(names)
	return fmt.Errorf("%w: candidates: %s", ErrAmbiguousTarget, strings.Join(names, ", "))
}

// names returns the sorted aliases; caller holds p.mu.
func (p *Pool) names() []string {
	ns := make([]string, 0, len(p.sessions))
	for n := range p.sessions {
		ns = append(ns, n)
	}
	sort.Strings(ns)
	return ns
}

// List returns every session summary sorted by alias for stable output.
func (p *Pool) List() []SessionInfo {
	p.mu.Lock()
	ss := make([]*Session, 0, len(p.sessions))
	for _, s := range p.sessions {
		ss = append(ss, s)
	}
	p.mu.Unlock()
	out := make([]SessionInfo, 0, len(ss))
	for _, s := range ss {
		out = append(out, s.Status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Remove closes a session, destroys its keys and drops it from the pool.
func (p *Pool) Remove(name string) error {
	p.mu.Lock()
	s, ok := p.sessions[name]
	if ok {
		delete(p.sessions, name)
	}
	p.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %q", ErrNoSession, name)
	}
	return s.Close()
}

// Len returns the number of sessions in the pool.
func (p *Pool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sessions)
}

// closeAll closes and removes every session, returning their aliases.
func (p *Pool) closeAll() []string {
	p.mu.Lock()
	ss := make([]*Session, 0, len(p.sessions))
	for _, s := range p.sessions {
		ss = append(ss, s)
	}
	p.sessions = make(map[string]*Session)
	p.mu.Unlock()
	names := make([]string, 0, len(ss))
	for _, s := range ss {
		names = append(names, s.name)
		_ = s.Close()
	}
	sort.Strings(names)
	return names
}
