package wire

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Keepalive sends application-level ping frames on the data channel when idle.
//
// Do NOT rely on WebSocket protocol-level ping: API Gateway's 10-minute idle
// timer counts application messages, and protocol-level ping/pong is not
// guaranteed to reset it. Hence application-level ping frames every
// PingInterval; the cost is one Lambda invocation per 4 minutes, negligible.
type Keepalive struct {
	send     func(Frame) error
	interval time.Duration
	timeout  time.Duration

	mu           sync.Mutex
	lastActivity time.Time
	waiting      bool
	pingSentAt   time.Time
}

// NewKeepalive builds a keepaliver; send writes one frame to the connection.
func NewKeepalive(send func(Frame) error, interval, timeout time.Duration) *Keepalive {
	return &Keepalive{
		send:         send,
		interval:     interval,
		timeout:      timeout,
		lastActivity: time.Now(),
	}
}

// Run sends a ping when idle for interval; if no pong arrives within timeout
// it returns an error so the caller can reconnect. It stops on ctx cancel.
func (k *Keepalive) Run(ctx context.Context) error {
	tick := k.interval / 4
	if tick <= 0 {
		tick = time.Millisecond
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			k.mu.Lock()
			now := time.Now()
			if k.waiting {
				if now.Sub(k.pingSentAt) >= k.timeout {
					k.mu.Unlock()
					return errors.New("wire: keepalive: pong timeout")
				}
				k.mu.Unlock()
				continue
			}
			if now.Sub(k.lastActivity) < k.interval {
				k.mu.Unlock()
				continue
			}
			err := k.send(Frame{T: TypePing})
			if err != nil {
				k.mu.Unlock()
				return err
			}
			k.waiting = true
			k.pingSentAt = now
			k.mu.Unlock()
		}
	}
}

// Touch resets the idle timer; call it on any send or receive activity.
func (k *Keepalive) Touch() {
	k.mu.Lock()
	k.lastActivity = time.Now()
	k.mu.Unlock()
}

// OnPong clears the waiting state when a pong arrives.
func (k *Keepalive) OnPong() {
	k.mu.Lock()
	k.waiting = false
	k.lastActivity = time.Now()
	k.mu.Unlock()
}
