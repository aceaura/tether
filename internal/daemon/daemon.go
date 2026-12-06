package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/transport/wss"
)

// Local-endpoint and lifecycle constants (requirements.md constant table).
const (
	// SocketName is the Unix socket file name.
	SocketName = "tether-control-daemon.sock"
	// PipePrefix is the Windows named-pipe prefix; the user SID is appended.
	PipePrefix = `\\.\pipe\tether-`
	// StartupTimeout bounds how long the CLI waits for the daemon to be ready.
	StartupTimeout = 10 * time.Second
	// RPCTimeout bounds non-exec RPCs.
	RPCTimeout = 15 * time.Second
	// IdleShutdown is how long an empty pool persists before the daemon exits.
	IdleShutdown = 30 * time.Minute
)

// Options tunes Run. The zero value selects production defaults.
type Options struct {
	// IdleShutdown overrides IdleShutdown when > 0 (tests inject a short one).
	IdleShutdown time.Duration
	// WSS carries transport tunables passed to each session pairing.
	WSS wss.Options
	// OnReady, when non-nil, is called once the endpoint is listening. It lets
	// launchers and tests observe readiness without polling.
	OnReady func()
}

// Daemon is the running tether-control-daemon: a session pool behind a local endpoint.
type Daemon struct {
	pool         *Pool
	opt          Options
	audit        *Audit
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
}

// Run is the daemon main function: it listens on the local endpoint, serves
// RPC connections and exits on context cancellation, shutdown RPC or idle
// timeout (design §9.1).
func Run(ctx context.Context, opt Options) error {
	ln, err := Listen()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	d := &Daemon{pool: NewPool(), opt: opt, shutdownCh: make(chan struct{})}
	audit, err := NewAudit(config.ClientAuditPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "tether-control-daemon: controller audit unavailable: %v\n", err)
	}
	d.audit = audit
	defer func() { _ = audit.Close() }()
	if opt.OnReady != nil {
		opt.OnReady()
	}
	go d.acceptLoop(ctx, ln)
	go d.idleWatch(ctx)

	select {
	case <-ctx.Done():
	case <-d.shutdownCh:
	}
	_ = ln.Close()
	d.pool.closeAll()
	return nil
}

func (d *Daemon) acceptLoop(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go d.serve(ctx, conn)
	}
}

// serve reads line-delimited RPC requests from one local connection and
// replies in order (design §9.1). The connection context cancels in-flight
// execs if the client disconnects.
func (d *Daemon) serve(ctx context.Context, conn net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()

	r := bufio.NewReaderSize(conn, maxRPCLine)
	w := bufio.NewWriter(conn)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var req Request
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		resp := d.dispatch(ctx, req)
		b, err := json.Marshal(resp)
		if err != nil {
			return
		}
		if _, err := w.Write(append(b, '\n')); err != nil {
			return
		}
		if err := w.Flush(); err != nil {
			return
		}
	}
}

// idleWatch exits the daemon once the pool has been empty for IdleShutdown
// (requirement 11A.5).
func (d *Daemon) idleWatch(ctx context.Context) {
	idle := d.opt.IdleShutdown
	if idle <= 0 {
		idle = IdleShutdown
	}
	interval := idle / 4
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	var emptySince time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if d.pool.Len() == 0 {
				if emptySince.IsZero() {
					emptySince = time.Now()
				}
				if time.Since(emptySince) >= idle {
					d.triggerShutdown()
					return
				}
			} else {
				emptySince = time.Time{}
			}
		}
	}
}

func (d *Daemon) triggerShutdown() {
	d.shutdownOnce.Do(func() { close(d.shutdownCh) })
}

// connect pairs a new session and adds it to the pool (connect RPC).
func (d *Daemon) connect(ctx context.Context, code, name, relay string) (SessionInfo, error) {
	s, err := Connect(ctx, ConnectOptions{Code: code, Name: name, Relay: relay, WSS: d.opt.WSS, Audit: d.audit})
	if err != nil {
		return SessionInfo{}, err
	}
	finalName, err := d.pool.Add(s)
	if err != nil {
		_ = s.Close()
		return SessionInfo{}, err
	}
	info := s.Status()
	// Daemon-level event: per-session events live in the session's own
	// <home>/client-audit-<sid8>.log (multi-session-desktop requirement 5.1).
	d.audit.Logf("CONNECT sid=%s name=%s relay=%s", info.SID, finalName, relay)
	return info, nil
}

// disconnect closes one target or all sessions (disconnect RPC).
func (d *Daemon) disconnect(target string, all bool) ([]string, error) {
	if all {
		closed := d.pool.closeAll()
		d.audit.Logf("DISCONNECT all closed=%v", closed)
		return closed, nil
	}
	s, err := d.pool.Resolve(target)
	if err != nil {
		return nil, err
	}
	name := s.name
	if err := d.pool.Remove(name); err != nil {
		return nil, err
	}
	d.audit.Logf("DISCONNECT sid=%s name=%s", s.sid, name)
	return []string{name}, nil
}
