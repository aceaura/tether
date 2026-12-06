// Package wss implements the default transport backend over WebSocket
// (design.md §1): pairing/hello handshakes, chunked encrypted send/receive,
// keepalive and ticket-based resume. It speaks the same line protocol to the
// Lambda WS relay and to a self-hosted tether-relay (requirement 3.4).
package wss

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// PairedInfo carries the result of a successful pairing handshake.
// design.md §1 refers to crypto.PairedInfo, but the crypto package does not
// define that type; the equivalent struct lives here so crypto stays
// untouched (it holds no relay-facing state, only end-side session material).
type PairedInfo struct {
	Sid     string
	Ticket  string
	PeerKey []byte // v2: the peer's Noise msg1 (client side only, nil for the agent); no longer an X25519 public key
	Session *crypto.Session

	// Long is the mode the relay echoed back in paired / resumed. It is
	// authoritative: a relay that does not understand the optional `long`
	// field echoes false and both ends must then behave as a temporary
	// session (multi-session-desktop design §wire).
	Long bool
}

// ErrRePairRequired marks a permanent relay rejection of a session
// (session_not_found / bad_ticket). It always wraps transport.ErrClosed, so
// every existing caller keeps its behaviour; a long-lived agent additionally
// uses it to decide that a fresh pairing is the only way forward
// (multi-session-desktop requirement 3.5).
var ErrRePairRequired = errors.New("wss: re-pair required")

// ErrPeerBye marks a session that ended because the other side said bye.
// A long-lived agent must not re-pair on it (requirement 3.8).
var ErrPeerBye = errors.New("wss: peer sent bye")

// QuotaWindow is the relay's per-IP rate-limit window; a long-lived session
// that is told rate_limited / unauthenticated waits at least this long before
// retrying so it never hammers the quota (requirement 3.6).
const QuotaWindow = 10 * time.Minute

// longBackoffCap bounds the long-lived reconnect schedule. Without a cap a
// flapping link retries in lockstep with the relay's 10-minute quota window;
// with it every reconnect stays well inside one window and the jitter spreads
// concurrent sessions of one IP apart (task 1.4).
const longBackoffCap = 60 * time.Second

// Options carries tunables; zero values select production defaults. Tests
// inject short backoff and a fake clock to keep reconnection and
// reassembly-timeout cases fast.
type Options struct {
	Backoff       func(attempt int) time.Duration // default: backoff (1s…30s ±20%); Long picks longBackoff
	Now           func() time.Time                // reassembler/dedupe clock
	SweepInterval time.Duration                   // partial-message sweep period (default 1s)
	PingInterval  time.Duration                   // default wire.PingInterval
	PongTimeout   time.Duration                   // default wire.PongTimeout
	DialTimeout   time.Duration                   // per-attempt resume dial timeout (default 10s)
	Debug         bool                            // wire logging; also enabled by TETHER_DEBUG=1

	// Long marks this connection as a long-lived session. hello carries it,
	// paired / resumed echo it back and the echo is authoritative: a long
	// connection never permanently closes on unauthenticated and waits out
	// the relay quota window on rate_limited / unauthenticated.
	Long bool

	// QuotaCooldown is the minimum wait after a relay rate_limited /
	// unauthenticated reply (default QuotaWindow). Long sessions only.
	QuotaCooldown time.Duration
}

func (o Options) withDefaults() Options {
	if o.Backoff == nil {
		if o.Long {
			o.Backoff = longBackoff
		} else {
			o.Backoff = backoff
		}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.SweepInterval <= 0 {
		o.SweepInterval = time.Second
	}
	if o.PingInterval <= 0 {
		o.PingInterval = wire.PingInterval
	}
	if o.PongTimeout <= 0 {
		o.PongTimeout = wire.PongTimeout
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = 10 * time.Second
	}
	if o.QuotaCooldown <= 0 {
		o.QuotaCooldown = QuotaWindow
	}
	if !o.Debug && os.Getenv("TETHER_DEBUG") == "1" {
		o.Debug = true
	}
	return o
}

// PairOptions configures the client side of a pairing.
type PairOptions struct {
	URL  string // ws:// or wss:// relay endpoint
	Code string // pair code as shown by the agent (normalized internally)
	Options
}

// HelloOptions configures the agent side of a pairing.
type HelloOptions struct {
	URL  string
	Code string        // agent-generated pair code
	TTL  time.Duration // agent lifetime advertised to the relay
	// PairTTL is the pair-code validity the agent asks the relay to honour.
	// Zero keeps the relay's own default (crypto.PairCodeTTL on both ends).
	PairTTL time.Duration
	Options
}

// ErrPairCollision is returned by Hello when the pair_hash is already
// registered; the caller should retry with a fresh code (requirement 8.1c).
var ErrPairCollision = errors.New("wss: pair_collision")

// FrameError is a relay err frame surfaced as a Go error.
type FrameError struct {
	Code string
	Msg  string
}

func (e *FrameError) Error() string { return fmt.Sprintf("wss: relay error %s: %s", e.Code, e.Msg) }

func frameErr(f wire.Frame) error {
	if f.Code == wire.CodePairCollision {
		return fmt.Errorf("%w: %s", ErrPairCollision, f.Msg)
	}
	return &FrameError{Code: f.Code, Msg: f.Msg}
}

// Pair is the client side: dial, send pair{v,ph}, wait for paired, then run
// the Noise_XXpsk3 handshake as responder (design.md §4.5): Read msg1 (from
// paired.pek, or forwarded as hs{seq:1} when it raced the match), Write msg2,
// Read msg3. The returned Conn is ready for Send/Recv: the Noise handshake
// completes synchronously before the Conn exists, so the ready gate never
// exposes data traffic before hs is done.
func Pair(ctx context.Context, opt PairOptions) (*Conn, PairedInfo, error) {
	code, u, err := dialSetup(opt.URL, opt.Code)
	if err != nil {
		return nil, PairedInfo{}, err
	}
	ws, err := dialWS(ctx, u)
	if err != nil {
		return nil, PairedInfo{}, err
	}
	c, info, err := clientHandshake(ctx, ws, u, code, opt.Options)
	if err != nil {
		ws.CloseNow()
		return nil, PairedInfo{}, err
	}
	return c, info, nil
}

// Hello is the agent side: dial, send hello{v,ph,ttl}, wait for hello_ok{sid},
// initialize Noise with psk=DerivePSK(code,sid) and send hs{seq:1} while
// pending, wait for the peer's pair to match (paired), then Read msg2 /
// Write msg3 (design.md §4.5). On pair_collision it returns an error wrapping
// ErrPairCollision so the caller can retry with a new code.
func Hello(ctx context.Context, opt HelloOptions) (*Conn, PairedInfo, error) {
	code, u, err := dialSetup(opt.URL, opt.Code)
	if err != nil {
		return nil, PairedInfo{}, err
	}
	ttl := opt.TTL
	if ttl <= 0 {
		ttl = 2 * time.Hour // agent.DefaultTTL
	}
	ws, err := dialWS(ctx, u)
	if err != nil {
		return nil, PairedInfo{}, err
	}
	c, info, err := agentHandshake(ctx, ws, u, code, ttl, opt.PairTTL, opt.Options)
	if err != nil {
		ws.CloseNow()
		return nil, PairedInfo{}, err
	}
	return c, info, nil
}

func dialSetup(rawURL, rawCode string) (code, u string, err error) {
	code, err = crypto.NormalizePairCode(rawCode)
	if err != nil {
		return "", "", err
	}
	u, err = validateURL(rawURL)
	if err != nil {
		return "", "", err
	}
	return code, u, nil
}

// clientHandshake drives the initiator half of §4.5 on a dialed ws.
func clientHandshake(ctx context.Context, ws *websocket.Conn, u, code string, opt Options) (*Conn, PairedInfo, error) {
	fail := func(err error) (*Conn, PairedInfo, error) {
		return nil, PairedInfo{}, err
	}
	if err := writeDirect(ctx, ws, wire.Frame{
		T:        wire.TypePair,
		V:        wire.ProtocolVersion,
		PairHash: crypto.PairHash(code),
	}); err != nil {
		return fail(err)
	}
	f, err := waitFrame(ctx, ws, wire.TypePaired)
	if err != nil {
		return fail(err)
	}
	sid := f.Sid
	psk, err := crypto.DerivePSK(code, sid)
	if err != nil {
		return fail(err)
	}
	// The agent sends msg1, so it is the Noise initiator; the client is the
	// responder (Read msg1, Write msg2, Read msg3).
	n, err := crypto.NewNoiseHandshake(false, psk, sid)
	if err != nil {
		return fail(err)
	}
	// msg1 normally rides in paired.pek; if the agent's hs{seq:1} reached the
	// relay after the match it is forwarded verbatim instead (§4.5 race note).
	var msg1 []byte
	if f.PeerKey != "" {
		msg1, err = base64.StdEncoding.DecodeString(f.PeerKey)
	} else {
		msg1, err = waitHS(ctx, ws, sid, wire.HSMsg1)
	}
	if err != nil {
		return fail(fmt.Errorf("wss: noise msg1: %w", err))
	}
	if err := n.Read(msg1); err != nil {
		return fail(handshakeFailed(ctx, ws, sid, err))
	}
	msg2, err := n.Write()
	if err != nil {
		return fail(handshakeFailed(ctx, ws, sid, err))
	}
	if err := writeHS(ctx, ws, sid, wire.HSMsg2, msg2); err != nil {
		return fail(err)
	}
	msg3, err := waitHS(ctx, ws, sid, wire.HSMsg3)
	if err != nil {
		return fail(err)
	}
	// A wrong pair code surfaces here: the PSK mixed in at msg3 fails the
	// transcript check (design.md §4.5).
	if err := n.Read(msg3); err != nil {
		return fail(handshakeFailed(ctx, ws, sid, err))
	}
	sess, err := noiseSession(n, sid, "client")
	if err != nil {
		return fail(err)
	}
	// The relay echoes the mode that actually took effect; a relay that
	// ignores `long` echoes false and this end must run as a temporary
	// session (design §wire, "以回显为准").
	opt.Long = f.Long
	c := newConn(u, "client", sid, f.Ticket, sess, opt)
	c.startEpoch(ws)
	return c, PairedInfo{Sid: sid, Ticket: f.Ticket, PeerKey: msg1, Session: sess, Long: f.Long}, nil
}

// agentHandshake drives the responder half of §4.5 on a dialed ws.
func agentHandshake(ctx context.Context, ws *websocket.Conn, u, code string, ttl, pairTTL time.Duration, opt Options) (*Conn, PairedInfo, error) {
	fail := func(err error) (*Conn, PairedInfo, error) {
		return nil, PairedInfo{}, err
	}
	hello := wire.Frame{
		T:        wire.TypeHello,
		V:        wire.ProtocolVersion,
		PairHash: crypto.PairHash(code),
		TTLSec:   int64(ttl.Seconds()),
		Long:     opt.Long,
	}
	if pairTTL > 0 {
		hello.PTTLSec = int64(pairTTL.Seconds())
	}
	if err := writeDirect(ctx, ws, hello); err != nil {
		return fail(err)
	}
	hok, err := waitFrame(ctx, ws, wire.TypeHelloOK)
	if err != nil {
		return fail(err)
	}
	if hok.Sid == "" {
		return fail(fmt.Errorf("wss: hello_ok without sid (protocol v%d requires it)", wire.ProtocolVersion))
	}
	sid := hok.Sid
	psk, err := crypto.DerivePSK(code, sid)
	if err != nil {
		return fail(err)
	}
	// The agent writes msg1 first: it is the Noise initiator (XX pattern).
	n, err := crypto.NewNoiseHandshake(true, psk, sid)
	if err != nil {
		return fail(err)
	}
	msg1, err := n.Write()
	if err != nil {
		return fail(err)
	}
	// hs{seq:1} goes out while still pending; the relay stashes it in the
	// pairing slot and delivers it to the client with paired.
	if err := writeHS(ctx, ws, sid, wire.HSMsg1, msg1); err != nil {
		return fail(err)
	}
	f, err := waitFrame(ctx, ws, wire.TypePaired)
	if err != nil {
		return fail(err)
	}
	if f.Sid != sid {
		return fail(fmt.Errorf("wss: paired sid %q != hello_ok sid %q", f.Sid, sid))
	}
	msg2, err := waitHS(ctx, ws, sid, wire.HSMsg2)
	if err != nil {
		return fail(err)
	}
	if err := n.Read(msg2); err != nil {
		return fail(handshakeFailed(ctx, ws, sid, err))
	}
	msg3, err := n.Write()
	if err != nil {
		return fail(handshakeFailed(ctx, ws, sid, err))
	}
	if err := writeHS(ctx, ws, sid, wire.HSMsg3, msg3); err != nil {
		return fail(err)
	}
	sess, err := noiseSession(n, sid, "agent")
	if err != nil {
		return fail(err)
	}
	// Only a relay that echoed `long` in paired grants a long lease; when it
	// stays silent this end must behave as a temporary session.
	opt.Long = opt.Long && f.Long
	c := newConn(u, "agent", sid, f.Ticket, sess, opt)
	c.startEpoch(ws)
	return c, PairedInfo{Sid: sid, Ticket: f.Ticket, Session: sess, Long: f.Long}, nil
}

// noiseSession derives the tether session key from the completed handshake
// and builds the AEAD session; §4.2 nonce/AAD semantics are unchanged.
func noiseSession(n *crypto.NoiseHandshake, sid, role string) (*crypto.Session, error) {
	key, err := n.SessionKey(sid)
	if err != nil {
		return nil, err
	}
	defer func() {
		for i := range key {
			key[i] = 0
		}
	}()
	return crypto.NewSession(key, sid, role)
}

// handshakeFailed reports a Noise failure to the peer with
// bye{reason:"handshake_failed"} (best effort) and returns the terminal error.
func handshakeFailed(ctx context.Context, ws *websocket.Conn, sid string, cause error) error {
	_ = writeDirect(ctx, ws, wire.Frame{T: wire.TypeBye, Sid: sid, Msg: wire.ReasonHandshakeFailed})
	return fmt.Errorf("wss: noise handshake failed (pair code mismatch?): %w", cause)
}

func writeHS(ctx context.Context, ws *websocket.Conn, sid string, seq int, msg []byte) error {
	return writeDirect(ctx, ws, wire.Frame{
		T:    wire.TypeHS,
		Sid:  sid,
		Seq:  seq,
		Body: base64.StdEncoding.EncodeToString(msg),
	})
}

// waitHS reads until hs{sid,seq} arrives and returns its decoded payload.
// err frames abort; an hs with a different seq is a protocol violation.
func waitHS(ctx context.Context, ws *websocket.Conn, sid string, seq int) ([]byte, error) {
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return nil, fmt.Errorf("wss: waiting for hs seq %d: %w", seq, err)
		}
		f, err := wire.Decode(b)
		if err != nil {
			continue
		}
		switch f.T {
		case wire.TypeHS:
			if f.Seq != seq || f.Sid != sid {
				return nil, fmt.Errorf("wss: unexpected hs seq=%d sid=%q while waiting for seq=%d sid=%q", f.Seq, f.Sid, seq, sid)
			}
			return base64.StdEncoding.DecodeString(f.Body)
		case wire.TypeErr:
			return nil, frameErr(f)
		case wire.TypeBye:
			return nil, fmt.Errorf("wss: peer aborted handshake: %s", f.Msg)
		}
	}
}

func validateURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("wss: invalid relay URL %q: %w", raw, err)
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return "", fmt.Errorf("wss: relay URL %q must be ws:// or wss://", raw)
	}
	return raw, nil
}

// waitFrame reads until the wanted control frame arrives; err frames abort.
func waitFrame(ctx context.Context, ws *websocket.Conn, want wire.Type) (wire.Frame, error) {
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return wire.Frame{}, fmt.Errorf("wss: waiting for %s: %w", want, err)
		}
		f, err := wire.Decode(b)
		if err != nil {
			continue
		}
		switch f.T {
		case want:
			return f, nil
		case wire.TypeErr:
			return wire.Frame{}, frameErr(f)
		}
	}
}

// dialWS performs one WebSocket dial with no protocol semantics. The HTTP
// client uses http.ProxyFromEnvironment so HTTPS_PROXY/HTTP_PROXY/NO_PROXY
// are honored (requirement 1.2); wss:// goes over TLS 443 (requirement 1.3).
func dialWS(ctx context.Context, rawURL string) (*websocket.Conn, error) {
	if _, err := validateURL(rawURL); err != nil {
		return nil, err
	}
	hc := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
		},
	}
	ws, _, err := websocket.Dial(ctx, rawURL, &websocket.DialOptions{HTTPClient: hc})
	if err != nil {
		return nil, fmt.Errorf("wss: dial %s: %w", rawURL, err)
	}
	ws.SetReadLimit(wire.MaxFrameBytes)
	return ws, nil
}

func writeDirect(ctx context.Context, ws *websocket.Conn, f wire.Frame) error {
	b, err := wire.Encode(f)
	if err != nil {
		return err
	}
	return ws.Write(ctx, websocket.MessageText, b)
}

// backoff returns the wait before reconnect attempt n: 1s, 2s, 4s, 8s, 16s,
// 30s, 30s… with ±20% jitter on every value (requirement 1.4).
func backoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	nominal := 30 * time.Second
	if attempt < 5 {
		nominal = time.Second << attempt
	}
	jitter := 0.8 + 0.4*rand.Float64()
	return time.Duration(float64(nominal) * jitter)
}

// longBackoff is the reconnect schedule of a long-lived session: 1s, 2s, 4s,
// 8s, 16s, 32s then a hard cap of longBackoffCap, with a wider ±25% jitter.
// The cap keeps a long session probing well inside the relay's 10-minute
// per-IP quota window while the jitter breaks up the resonance of several
// sessions reconnecting together (task 1.4, requirement 3.6).
func longBackoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	nominal := longBackoffCap
	if attempt < 6 {
		nominal = time.Second << attempt
		if nominal > longBackoffCap {
			nominal = longBackoffCap
		}
	}
	jitter := 0.75 + 0.5*rand.Float64()
	return time.Duration(float64(nominal) * jitter)
}
