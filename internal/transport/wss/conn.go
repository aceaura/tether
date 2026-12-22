package wss

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// Conn is a transport.Transport over one logical session that survives
// WebSocket reconnection via ticket resume (requirement 3A). The crypto
// Session object — and therefore the nonce counters — is never rebuilt on
// resume (requirement 3A.7); resume rebinds tickets only and never re-runs
// the Noise handshake. A Conn is only constructed after the §4.5 hs exchange
// completes, so the ready gate never admits data before the handshake is done.
type Conn struct {
	url  string
	sid  string
	role string
	sess *crypto.Session // immutable after construction (tests may inject)
	opt  Options

	mu          sync.Mutex
	ws          *websocket.Conn // nil while reconnecting
	ticket      string
	ready       chan struct{} // closed when connected; replaced on disconnect
	closed      bool
	closeErr    error
	ka          *wire.Keepalive
	epochCancel context.CancelFunc

	writeMu sync.Mutex // serializes frame writes on the current ws
	sendMu  sync.Mutex // one logical message at a time: seal order == wire order

	baseCtx      context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	disconnected chan struct{} // buffered 1; readLoop → resumeLoop
	inbox        chan []byte   // reassembled ciphertexts awaiting Recv

	reasm  *wire.Reassembler
	dedupe *wire.Dedupe

	// long is the mode the relay echoed back (paired / resumed). It is
	// authoritative and may change across a resume.
	long atomic.Bool
	// quotaWait holds a pending extra wait (ns) imposed by a relay
	// rate_limited / unauthenticated reply; resumeLoop consumes it.
	quotaWait atomic.Int64

	// Test observation counters.
	resumes        atomic.Int64
	reassemblyErrs atomic.Int64
}

var _ transport.Transport = (*Conn)(nil)

func newConn(u, role, sid, ticket string, sess *crypto.Session, opt Options) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	o := opt.withDefaults()
	c := &Conn{
		url:          u,
		sid:          sid,
		role:         role,
		sess:         sess,
		opt:          o,
		ticket:       ticket,
		ready:        make(chan struct{}),
		baseCtx:      ctx,
		cancel:       cancel,
		done:         make(chan struct{}),
		disconnected: make(chan struct{}, 1),
		inbox:        make(chan []byte, 256),
		reasm:        wire.NewReassembler(o.Now),
		dedupe:       wire.NewDedupe(wire.DedupeWindow, o.Now),
	}
	c.long.Store(o.Long)
	go c.resumeLoop()
	go c.sweepLoop()
	return c
}

// Long reports the session mode the relay last echoed (paired / resumed).
// False means the session must behave as a temporary one.
func (c *Conn) Long() bool { return c.long.Load() }

// SessionID returns the session id, stable across reconnections.
func (c *Conn) SessionID() string { return c.sid }

// Send encrypts, chunks and writes one Envelope. While the connection is
// reconnecting it blocks instead of failing (requirement 3A.4). If the
// connection drops mid-message, the whole message is rewritten after resume:
// duplicate seqs are idempotent at the reassembler and fully redelivered
// messages are dropped by the dedupe table.
func (c *Conn) Send(ctx context.Context, e transport.Envelope) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	// Marshal once: Seal increments the nonce counter exactly once per
	// logical message, even if frames must be rewritten after a reconnect.
	frames, err := wire.Marshal(c.sess, c.sid, e)
	if err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.waitReady(ctx); err != nil {
			return err
		}
		c.mu.Lock()
		epoch := c.ws
		c.mu.Unlock()
		var werr error
		for _, f := range frames {
			if werr = c.writeFrame(ctx, f); werr != nil {
				break
			}
		}
		if werr == nil {
			// A write can "succeed" into the TCP buffer of a connection that
			// just died. If the epoch changed while writing, rewrite the whole
			// message on the new connection (duplicate seqs are idempotent,
			// completed mids are deduped).
			c.mu.Lock()
			same := c.ws == epoch && !c.closed
			c.mu.Unlock()
			if same {
				return nil
			}
		}
		if werr != nil {
			if errors.Is(werr, transport.ErrClosed) {
				return werr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		// Transient write failure or epoch change: waitReady blocks until
		// resume completes.
	}
}

// Recv takes one reassembled ciphertext and decrypts it into an Envelope.
// Since v2 the pair code is confirmed during the Noise handshake (§4.5);
// a data message failing to decrypt still terminates the session (tamper or
// injected-session defense in depth, TestWrongPairCodeFails).
func (c *Conn) Recv(ctx context.Context) (transport.Envelope, error) {
	select {
	case <-c.done:
		return transport.Envelope{}, c.closedErr()
	default:
	}
	select {
	case <-c.done:
		return transport.Envelope{}, c.closedErr()
	case ct := <-c.inbox:
		e, err := wire.Unmarshal(c.sess, ct)
		if err != nil {
			err = fmt.Errorf("%w: data decrypt failed (pair code mismatch?): %v", transport.ErrClosed, err)
			c.shutdown(err)
			return transport.Envelope{}, err
		}
		return e, nil
	case <-ctx.Done():
		return transport.Envelope{}, ctx.Err()
	}
}

// Close sends bye, closes the connection and destroys the session keys.
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	ws := c.ws
	c.mu.Unlock()
	if ws != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		b, err := wire.Encode(wire.Frame{T: wire.TypeBye, Sid: c.sid, Msg: "closed"})
		if err == nil {
			c.writeMu.Lock()
			_ = ws.Write(ctx, websocket.MessageText, b)
			c.writeMu.Unlock()
			c.logFrame("send", wire.Frame{T: wire.TypeBye, Sid: c.sid, Msg: "closed"})
		}
		cancel()
	}
	c.shutdown(transport.ErrClosed)
	return nil
}

// readLoop is the only reader goroutine on the current WebSocket: control
// frames are handled inline, data frames go to the reassembler and completed
// messages are queued for Recv.
func (c *Conn) readLoop(ws *websocket.Conn, ctx context.Context) {
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			c.noteDisconnect(ws)
			return
		}
		f, err := wire.Decode(b)
		if err != nil {
			c.logf("recv undecodable frame: %v", err)
			continue
		}
		c.logFrame("recv", f)
		c.touch()
		switch f.T {
		case wire.TypeData:
			ct, complete, err := c.reasm.Add(f)
			if err != nil {
				c.logf("reassemble %s: %v", f.MsgID, err)
				continue
			}
			if complete && !c.dedupe.Seen(f.MsgID) {
				select {
				case c.inbox <- ct:
				case <-c.done:
					return
				case <-ctx.Done():
					return
				}
			}
		case wire.TypePong:
			c.mu.Lock()
			ka := c.ka
			c.mu.Unlock()
			if ka != nil {
				ka.OnPong()
			}
		case wire.TypePing:
			_ = c.writeFrame(context.Background(), wire.Frame{T: wire.TypePong})
		case wire.TypeBye:
			c.shutdown(fmt.Errorf("%w: %w: %s", transport.ErrClosed, ErrPeerBye, f.Msg))
			return
		case wire.TypeErr:
			switch f.Code {
			case wire.CodeReassemblyFailed:
				// Peer dropped one of our partial messages; upper layer resends.
				c.reassemblyErrs.Add(1)
				c.logf("peer reported reassembly_failed for mid=%s", f.Msg)
			case wire.CodeSessionNotFound, wire.CodeBadTicket:
				// Permanent: the relay dropped the session record, so a
				// long-lived agent has to re-pair (requirement 3.5).
				c.shutdown(fmt.Errorf("%w: %w: relay error %s: %s",
					transport.ErrClosed, ErrRePairRequired, f.Code, f.Msg))
				return
			case wire.CodeUnauthenticated:
				if c.long.Load() {
					// A long-lived session must never be dropped on an auth
					// window error: wait out the quota and reconnect.
					c.noteQuota()
					c.logf("relay error %s: %s (long session: reconnecting after cooldown)", f.Code, f.Msg)
					c.noteDisconnect(ws)
					return
				}
				c.shutdown(fmt.Errorf("%w: relay error %s: %s", transport.ErrClosed, f.Code, f.Msg))
				return
			case wire.CodeRateLimited:
				if c.long.Load() {
					c.noteQuota()
				}
				c.logf("relay error %s: %s", f.Code, f.Msg)
			default:
				c.logf("relay error %s: %s", f.Code, f.Msg)
			}
		default:
			// paired/resumed/hello_ok are consumed during handshake/resume.
		}
	}
}

// resumeLoop detects disconnects, reconnects with backoff and rebinds the
// session with resume{sid,ticket}. session_not_found/bad_ticket terminate the
// session permanently (requirement 3A.8: a restarted process lost its keys);
// a long-lived session instead surfaces ErrRePairRequired so its owner can
// pair again (requirement 3.5), and rate_limited / unauthenticated never
// terminate it at all (requirement 3.6).
func (c *Conn) resumeLoop() {
	for {
		select {
		case <-c.done:
			return
		case <-c.disconnected:
		}
		attempt := 0
		for {
			if c.isClosed() {
				return
			}
			wait := c.opt.Backoff(attempt)
			if q := time.Duration(c.quotaWait.Swap(0)); q > wait {
				wait = q
				c.logf("resume waiting %s for the relay quota window", wait)
			}
			select {
			case <-time.After(wait):
			case <-c.done:
				return
			}
			ctx, cancel := context.WithTimeout(c.baseCtx, c.opt.DialTimeout)
			ws, err := dialWS(ctx, c.url)
			if err == nil {
				err = c.doResume(ctx, ws)
			}
			cancel()
			if err == nil {
				c.resumes.Add(1)
				break
			}
			if errors.Is(err, transport.ErrClosed) {
				return // permanent: shutdown already done
			}
			c.logf("resume attempt %d failed: %v", attempt+1, err)
			attempt++
		}
	}
}

// noteQuota arms the extra wait resumeLoop must honour before the next dial:
// at least the relay's quota window, plus up to 20% jitter so several long
// sessions behind one IP do not retry on the same tick.
func (c *Conn) noteQuota() {
	j := 1 + 0.2*rand.Float64()
	c.quotaWait.Store(int64(float64(c.opt.QuotaCooldown) * j))
}

// doResume runs on a freshly dialed ws before readLoop takes over reading.
func (c *Conn) doResume(ctx context.Context, ws *websocket.Conn) error {
	c.mu.Lock()
	tk := c.ticket
	c.mu.Unlock()
	err := writeDirect(ctx, ws, wire.Frame{
		T:      wire.TypeResume,
		V:      wire.ProtocolVersion,
		Sid:    c.sid,
		Ticket: tk,
	})
	if err != nil {
		ws.CloseNow()
		return err
	}
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			ws.CloseNow()
			return err
		}
		f, err := wire.Decode(b)
		if err != nil {
			continue
		}
		c.logFrame("recv", f)
		switch f.T {
		case wire.TypeResumed:
			c.mu.Lock()
			c.ticket = f.Ticket // one-time ticket rotated; keys/counters untouched
			c.mu.Unlock()
			c.long.Store(f.Long) // relay echo is authoritative
			c.startEpoch(ws)
			return nil
		case wire.TypeErr:
			ws.CloseNow()
			switch f.Code {
			case wire.CodeSessionNotFound, wire.CodeBadTicket:
				err := fmt.Errorf("%w: %w: resume rejected (%s), re-pair required",
					transport.ErrClosed, ErrRePairRequired, f.Code)
				c.shutdown(err)
				return err
			case wire.CodeUnauthenticated:
				// Temporary sessions keep the historical behaviour (retry);
				// a long-lived one additionally waits out the quota window.
				if c.long.Load() {
					c.noteQuota()
				}
				return frameErr(f)
			case wire.CodeRateLimited:
				if c.long.Load() {
					c.noteQuota()
				}
				return frameErr(f)
			default:
				return frameErr(f)
			}
		}
	}
}

// keepaliveLoop sends fixed-period application-level pings and force-closes
// the connection on pong timeout so resumeLoop reconnects. Relay-side ping
// handling also verifies that the session record still exists.
func (c *Conn) keepaliveLoop(ws *websocket.Conn, ctx context.Context, ka *wire.Keepalive) {
	if err := ka.Run(ctx); err != nil && ctx.Err() == nil {
		c.logf("keepalive: %v", err)
		ws.CloseNow()
	}
}

// sweepLoop periodically drops partial messages past wire.ReassembleTimeout
// and replies err{reassembly_failed} (requirement 3A.2).
func (c *Conn) sweepLoop() {
	t := time.NewTicker(c.opt.SweepInterval)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			for _, mid := range c.reasm.Sweep() {
				_ = c.writeFrame(context.Background(), wire.Frame{
					T:    wire.TypeErr,
					Sid:  c.sid,
					Code: wire.CodeReassemblyFailed,
					Msg:  mid,
				})
			}
			c.dedupe.Sweep()
		}
	}
}

// startEpoch adopts a connected ws: closes the ready gate and spawns the
// per-connection reader and keepalive goroutines.
func (c *Conn) startEpoch(ws *websocket.Conn) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		ws.CloseNow()
		return
	}
	ctx, cancel := context.WithCancel(c.baseCtx)
	c.ws = ws
	c.epochCancel = cancel
	ka := wire.NewKeepalive(func(f wire.Frame) error {
		return c.writeFrame(context.Background(), f)
	}, c.opt.PingInterval, c.opt.PongTimeout)
	c.ka = ka
	close(c.ready)
	c.mu.Unlock()
	go c.readLoop(ws, ctx)
	go c.keepaliveLoop(ws, ctx, ka)
}

// noteDisconnect marks the current connection dead (identity-checked so a
// stale readLoop cannot clobber a newer epoch) and wakes resumeLoop.
func (c *Conn) noteDisconnect(ws *websocket.Conn) {
	c.mu.Lock()
	if c.closed || c.ws != ws {
		c.mu.Unlock()
		return
	}
	c.ws = nil
	c.ready = make(chan struct{})
	c.ka = nil
	if c.epochCancel != nil {
		c.epochCancel()
		c.epochCancel = nil
	}
	c.mu.Unlock()
	select {
	case c.disconnected <- struct{}{}:
	default:
	}
}

// waitReady blocks until connected, permanently closed, or ctx done.
func (c *Conn) waitReady(ctx context.Context) error {
	for {
		c.mu.Lock()
		if c.closed {
			err := c.closeErr
			c.mu.Unlock()
			return err
		}
		if c.ws != nil {
			c.mu.Unlock()
			return nil
		}
		ready := c.ready
		c.mu.Unlock()
		select {
		case <-ready:
		case <-c.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// writeFrame writes one frame to the current connection, serializing writers.
func (c *Conn) writeFrame(ctx context.Context, f wire.Frame) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return transport.ErrClosed
	}
	ws := c.ws
	c.mu.Unlock()
	if ws == nil {
		return transport.ErrReconnecting
	}
	b, err := wire.Encode(f)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	c.writeMu.Lock()
	err = writeMessage(wctx, ws, b)
	c.writeMu.Unlock()
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // caller cancellation must not kill a healthy conn
		}
		c.noteDisconnect(ws)
		return err
	}
	c.logFrame("send", f)
	c.touch()
	return nil
}

// writeMessage writes one WebSocket text message. Payloads above the API
// Gateway WebSocket frame quota (WSFrameBytes = 32 KB) are split into
// continuation frames so the relay reassembles them into a single message
// (≤ MaxFrameBytes = 128 KB). coder/websocket's Conn.Write emits one frame and
// would trip the 32 KB quota (close code 1009); Conn.Writer fragments.
func writeMessage(ctx context.Context, ws *websocket.Conn, b []byte) error {
	if len(b) <= wire.WSFrameBytes {
		return ws.Write(ctx, websocket.MessageText, b)
	}
	w, err := ws.Writer(ctx, websocket.MessageText)
	if err != nil {
		return err
	}
	for off := 0; off < len(b); off += wire.WSFrameBytes {
		end := off + wire.WSFrameBytes
		if end > len(b) {
			end = len(b)
		}
		if _, err := w.Write(b[off:end]); err != nil {
			_ = w.Close()
			return err
		}
	}
	return w.Close()
}

// shutdown permanently closes the session: no resume is attempted.
func (c *Conn) shutdown(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = err
	ws := c.ws
	c.ws = nil
	close(c.done)
	c.cancel()
	c.mu.Unlock()
	if ws != nil {
		ws.CloseNow()
	}
	c.sess.Destroy()
}

func (c *Conn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// connected reports whether a live WebSocket is currently attached.
func (c *Conn) connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ws != nil && !c.closed
}

func (c *Conn) closedErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeErr
}

func (c *Conn) touch() {
	c.mu.Lock()
	ka := c.ka
	c.mu.Unlock()
	if ka != nil {
		ka.Touch()
	}
}

func (c *Conn) logf(format string, args ...any) {
	if c.opt.Debug {
		log.Printf("wss: "+format, args...)
	}
}

// logFrame emits one line per frame with t/sid/mid/seq/last/len only — never
// the Body content or key material (requirement 12.1).
func (c *Conn) logFrame(dir string, f wire.Frame) {
	if c.opt.Debug {
		log.Printf("wss: %s t=%s sid=%s mid=%s seq=%d last=%t len=%d",
			dir, f.T, f.Sid, f.MsgID, f.Seq, f.Last, len(f.Body))
	}
}
