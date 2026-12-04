package wss

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/transport/stub"
	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// testRelay is the relay control surface the task-10 tests actually use.
// *stub.Relay satisfies it directly; in TETHER_WSS_RELAY=real mode a
// tether-relay process behind a fault-injection WS proxy (realRelay below)
// implements the same semantics (task 17).
type testRelay interface {
	URL() string
	DropNext(n int)
	KillConn(role string)
	Reorder(on bool)
	FramesSeen() int64
	MsgCount() int
	ByesSeen() int64
	PendingPairs() int
}

func newTestRelay(t *testing.T) testRelay {
	t.Helper()
	if os.Getenv("TETHER_WSS_RELAY") == "real" {
		return newRealRelay(t)
	}
	return stub.NewRelay(t)
}

// relayBinPath is the tether-relay binary built once by TestMain in real
// mode. The path is also exported through TETHER_WSS_RELAY_BIN so the
// TestProxyEnvHonored child process reuses it instead of rebuilding.
var relayBinPath string

func TestMain(m *testing.M) {
	if os.Getenv("TETHER_WSS_RELAY") != "real" {
		os.Exit(m.Run())
	}
	bin, tmpDir, err := ensureRelayBin()
	if err != nil {
		fmt.Fprintln(os.Stderr, "wss: build tether-relay:", err)
		os.Exit(1)
	}
	relayBinPath = bin
	os.Setenv("TETHER_WSS_RELAY_BIN", bin)
	code := m.Run()
	if tmpDir != "" {
		os.RemoveAll(tmpDir)
	}
	os.Exit(code)
}

// ensureRelayBin builds ./cmd/tether-relay into a temp dir (once per test
// process tree) and returns the binary path plus the temp dir to remove.
func ensureRelayBin() (bin, tmpDir string, err error) {
	if p := os.Getenv("TETHER_WSS_RELAY_BIN"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, "", nil
		}
	}
	root, err := filepath.Abs("../../..") // tests run in internal/transport/wss
	if err != nil {
		return "", "", err
	}
	tmpDir, err = os.MkdirTemp("", "tether-wss-relay-")
	if err != nil {
		return "", "", err
	}
	name := "tether-relay-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin = filepath.Join(tmpDir, name)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/tether-relay")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(tmpDir)
		return "", "", fmt.Errorf("go build: %w\n%s", err, out)
	}
	return bin, tmpDir, nil
}

// newRealRelay starts one dedicated tether-relay process on a free loopback
// port and fronts it with the fault-injection proxy. Cleanup order (LIFO):
// proxy conns/server first, then the relay process (Kill+Wait).
func newRealRelay(t *testing.T) testRelay {
	t.Helper()
	if relayBinPath == "" {
		t.Fatal("TETHER_WSS_RELAY=real but no relay binary (TestMain did not run?)")
	}
	p := &realRelay{
		upstream:   startRelayProcess(t),
		conns:      make(map[*proxyConn]struct{}),
		reorderBuf: make(map[string][]wire.Frame),
		mids:       make(map[string]struct{}),
		pairedSids: make(map[string]bool),
	}
	p.srv = httptest.NewServer(http.HandlerFunc(p.handle))
	t.Cleanup(func() {
		p.mu.Lock()
		for c := range p.conns {
			c.end.CloseNow()
			c.up.CloseNow()
		}
		p.mu.Unlock()
		p.srv.Close()
	})
	return p
}

// startRelayProcess launches tether-relay -listen 127.0.0.1:<free port> and
// waits until it accepts TCP connections. A port stolen between probe and
// bind is retried with a fresh port.
func startRelayProcess(t *testing.T) string {
	t.Helper()
	for attempt := 0; attempt < 3; attempt++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("probe free port: %v", err)
		}
		addr := l.Addr().String()
		l.Close()

		out := &lockedBuffer{}
		cmd := exec.Command(relayBinPath, "-listen", addr)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			t.Fatalf("start tether-relay: %v", err)
		}
		waitDone := make(chan struct{})
		go func() { _ = cmd.Wait(); close(waitDone) }()
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-waitDone })

		if waitRelayListen(addr, waitDone) {
			return "ws://" + addr
		}
		select {
		case <-waitDone: // exited early (e.g. port race): retry a fresh port
			continue
		default:
		}
		t.Fatalf("tether-relay never listened on %s\n%s", addr, out.String())
	}
	t.Fatalf("tether-relay failed to start after 3 attempts")
	return ""
}

func waitRelayListen(addr string, waitDone <-chan struct{}) bool {
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case <-waitDone:
			return false
		default:
		}
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// realRelay is the fault-injection WS proxy in front of one tether-relay
// process. It accepts the test-side WebSocket, dials the relay's WebSocket
// and passes text frames through verbatim, parsing wire.Frame JSON only for
// fault injection and accounting. Semantics mirror stub.Relay:
//   - DropNext(n): drop the next n data frames (still counted in FramesSeen).
//   - Reorder(on): buffer chunks per MsgID until Last, forward in reverse.
//   - KillConn(role): close every authed connection of that role; the proxy
//     keeps accepting so resume can reconnect.
//   - FramesSeen/MsgCount/ByesSeen/PendingPairs are counted at the proxy.
//
// Role is taken from the authoritative paired/resumed frames (hello→agent
// and pair→client first frames agree with them; resume may be either role).
type realRelay struct {
	upstream string
	srv      *httptest.Server

	mu         sync.Mutex
	conns      map[*proxyConn]struct{}
	drop       int
	reorder    bool
	reorderBuf map[string][]wire.Frame
	dataFrames int64
	mids       map[string]struct{}
	byes       int64
	pending    int
	pairedSids map[string]bool
}

type proxyConn struct {
	p   *realRelay
	end *websocket.Conn // test-side
	up  *websocket.Conn // relay-side

	emu    sync.Mutex // serializes writes to end (pumpUp + err delivery)
	killed atomic.Bool

	// Guarded by p.mu.
	role           string // "agent" | "client" once paired/resumed (authed)
	sid            string
	pairRegistered bool // hello_ok seen; slot may still be pending
}

func (p *realRelay) URL() string {
	return strings.Replace(p.srv.URL, "http://", "ws://", 1)
}

func (p *realRelay) DropNext(n int) {
	p.mu.Lock()
	p.drop = n
	p.mu.Unlock()
}

func (p *realRelay) Reorder(on bool) {
	p.mu.Lock()
	p.reorder = on
	if !on {
		p.reorderBuf = make(map[string][]wire.Frame)
	}
	p.mu.Unlock()
}

func (p *realRelay) KillConn(role string) {
	p.mu.Lock()
	var victims []*proxyConn
	for c := range p.conns {
		if c.role == role && !c.killed.Load() {
			victims = append(victims, c)
		}
	}
	for _, c := range victims {
		c.killed.Store(true)
	}
	p.mu.Unlock()
	// Close the relay side first and give the relay time to process the
	// disconnect (detach → outbox) before the endpoint notices, mirroring
	// the stub's synchronous detach under its mutex.
	for _, c := range victims {
		c.up.CloseNow()
	}
	time.Sleep(50 * time.Millisecond)
	for _, c := range victims {
		c.end.CloseNow()
	}
}

func (p *realRelay) FramesSeen() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dataFrames
}

func (p *realRelay) MsgCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.mids)
}

func (p *realRelay) ByesSeen() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byes
}

func (p *realRelay) PendingPairs() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pending
}

func (p *realRelay) handle(w http.ResponseWriter, req *http.Request) {
	end, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	end.SetReadLimit(wire.MaxFrameBytes)
	dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	// Proxy: nil so the upstream dial never goes through HTTP_PROXY (the
	// TestProxyEnvHonored child sets it process-wide).
	up, _, err := websocket.Dial(dctx, p.upstream, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &http.Transport{Proxy: nil}},
	})
	cancel()
	if err != nil {
		end.CloseNow()
		return
	}
	up.SetReadLimit(wire.MaxFrameBytes)
	pc := &proxyConn{p: p, end: end, up: up}
	p.mu.Lock()
	p.conns[pc] = struct{}{}
	p.mu.Unlock()

	go p.pumpUp(pc)
	p.pumpDown(pc) // endpoint → relay, runs until the endpoint side closes

	p.mu.Lock()
	delete(p.conns, pc)
	if pc.pairRegistered && !p.pairedSids[pc.sid] {
		p.pending-- // pending agent gone: slot released, like stub.removeConn
	}
	p.mu.Unlock()
	pc.up.CloseNow()
	if !pc.killed.Load() {
		pc.end.CloseNow()
	}
}

// pumpUp forwards relay → endpoint frames verbatim, tracking role/sid and
// pairing-slot lifecycle from the control frames the relay sends.
func (p *realRelay) pumpUp(pc *proxyConn) {
	for {
		_, b, err := pc.up.Read(context.Background())
		if err != nil {
			pc.closeBoth()
			return
		}
		if f, derr := wire.Decode(b); derr == nil {
			p.mu.Lock()
			switch f.T {
			case wire.TypeHelloOK:
				p.pending++
				pc.pairRegistered = true
			case wire.TypePaired:
				pc.role, pc.sid = f.Role, f.Sid
				if !p.pairedSids[f.Sid] {
					p.pairedSids[f.Sid] = true // matching consumes the slot
					if p.pending > 0 {
						p.pending--
					}
				}
			case wire.TypeResumed:
				pc.role, pc.sid = f.Role, f.Sid
			}
			p.mu.Unlock()
		}
		if err := pc.writeEnd(b); err != nil {
			pc.closeBoth()
			return
		}
	}
}

// pumpDown forwards endpoint → relay frames, applying DropNext/Reorder to
// data frames and counting data/mids/byes exactly like stub.onData/onBye.
func (p *realRelay) pumpDown(pc *proxyConn) {
	for {
		_, b, err := pc.end.Read(context.Background())
		if err != nil {
			return
		}
		f, derr := wire.Decode(b)
		if derr != nil {
			if pc.writeUp(b) != nil { // let the relay answer malformed frames
				return
			}
			continue
		}
		p.mu.Lock()
		switch f.T {
		case wire.TypeData:
			pc.sid = f.Sid
			p.dataFrames++
			p.mids[f.MsgID] = struct{}{}
			if p.drop > 0 {
				p.drop--
				p.mu.Unlock()
				continue
			}
			if p.reorder {
				buf := append(p.reorderBuf[f.MsgID], f)
				if !f.Last {
					p.reorderBuf[f.MsgID] = buf
					p.mu.Unlock()
					continue
				}
				delete(p.reorderBuf, f.MsgID)
				for i, j := 0, len(buf)-1; i < j; i, j = i+1, j-1 {
					buf[i], buf[j] = buf[j], buf[i]
				}
				p.mu.Unlock()
				for _, ff := range buf {
					eb, eerr := wire.Encode(ff)
					if eerr != nil || pc.writeUp(eb) != nil {
						return
					}
				}
				continue
			}
		case wire.TypeBye:
			p.byes++
		}
		p.mu.Unlock()
		if pc.writeUp(b) != nil {
			return
		}
	}
}

func (pc *proxyConn) closeBoth() {
	pc.up.CloseNow()
	if !pc.killed.Load() { // KillConn closes the end side itself, after a delay
		pc.end.CloseNow()
	}
}

// writeUp is only called from pumpDown: one writer goroutine per direction.
func (pc *proxyConn) writeUp(b []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return pc.up.Write(ctx, websocket.MessageText, b)
}

func (pc *proxyConn) writeEnd(b []byte) error {
	pc.emu.Lock()
	defer pc.emu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return pc.end.Write(ctx, websocket.MessageText, b)
}
