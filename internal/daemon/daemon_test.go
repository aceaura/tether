package daemon

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/agentcore"
	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/policy"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/transport/stub"
	"github.com/aceaura/tether/internal/transport/wss"
)

// All tests redirect TETHER_HOME to a temp dir so they never touch the real
// ~/.tether (requirement 14.5), and run against the in-process stub relay so
// no AWS credentials or network are needed (requirement 14.2).

func fastOpts() wss.Options {
	return wss.Options{
		Backoff:       func(int) time.Duration { return 10 * time.Millisecond },
		SweepInterval: 20 * time.Millisecond,
	}
}

func testCaps() caps.Capabilities {
	sh := caps.Shell{Name: "sh", Family: caps.FamilyPOSIX, Path: "/bin/sh", Default: true, Recommended: true}
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		sh = caps.Shell{Name: "cmd", Family: caps.FamilyCmd, Path: filepath.Join(root, "System32", "cmd.exe"), Default: true}
	}
	return caps.Capabilities{
		OS: runtime.GOOS, Arch: runtime.GOARCH, User: "tester", Hostname: "testhost",
		Policy: "auto", Shells: []caps.Shell{sh}, ShellDefault: sh.Name, ShellRecommended: sh.Name,
		AgentVersion: "test", TTLLeftS: 3600,
	}
}

func echoCmd() string { return "echo hi" }

func sleepCmd() string {
	if runtime.GOOS == "windows" {
		return "ping -n 3 127.0.0.1 >NUL"
	}
	return "sleep 1"
}

// startAgent registers a pairing slot on the stub and launches a real agent
// core once the client pairs. It returns the pair code.
func startAgent(t *testing.T, r *stub.Relay) string {
	t.Helper()
	code, _ := startAgentOpt(t, r, nil)
	return code
}

// startAgentOpt is startAgent with an Options hook so ops tests can inject
// fake hid/screencap backends and capability fields. The returned stop func
// shuts the agent down early (sending BYE) and waits for it to exit.
func startAgentOpt(t *testing.T, r *stub.Relay, opt func(*agentcore.Options)) (string, func()) {
	t.Helper()
	code, err := crypto.NewPairCode()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		conn, info, err := wss.Hello(ctx, wss.HelloOptions{URL: r.URL(), Code: code, TTL: time.Hour, Options: fastOpts()})
		if err != nil {
			return
		}
		audit, _ := agentcore.NewAudit(filepath.Join(config.Home(), "agent-audit.log"))
		pol, _ := policy.New(policy.ModeAuto, io.Discard, nil)
		ao := agentcore.Options{
			Transport: conn, Policy: pol, Caps: testCaps(), Audit: audit,
			Secret: info.Session.HMACSecret(), TTL: time.Hour, Idle: time.Hour, HeartbeatInterval: time.Hour,
		}
		if opt != nil {
			opt(&ao)
		}
		a, err := agentcore.New(ao)
		if err != nil {
			return
		}
		_ = a.Run(ctx)
		_ = audit.Close()
	}()
	// Stop the agent and wait for it to release its audit file handle before
	// the temp dir is removed (Windows cannot delete an open file).
	t.Cleanup(func() {
		cancel()
		select {
		case <-agentDone:
		case <-time.After(5 * time.Second):
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for r.PendingPairs() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("hello pairing slot never registered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return code, func() {
		cancel()
		select {
		case <-agentDone:
		case <-time.After(5 * time.Second):
		}
	}
}

// startDaemon runs Run in-process and returns a ready RPC client.
func startDaemon(t *testing.T, opt Options) *Client {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, opt) }()
	t.Cleanup(func() { cancel(); <-done })
	return dialDaemon(t)
}

// dialDaemon dials an already-running daemon and confirms readiness.
func dialDaemon(t *testing.T) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		conn, err := Dial(ctx)
		if err == nil {
			c := NewClient(conn)
			var v map[string]string
			if c.Call(ctx, "ping", nil, &v) == nil {
				t.Cleanup(func() { c.Close() })
				return c
			}
			c.Close()
		}
		if ctx.Err() != nil {
			t.Fatal("daemon never became ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func connectSession(t *testing.T, c *Client, code, name, relay string) SessionInfo {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var info SessionInfo
	if err := c.Call(ctx, "connect", map[string]string{"code": code, "name": name, "relay": relay}, &info); err != nil {
		t.Fatalf("connect: %v", err)
	}
	return info
}

func TestResolveEmptyPool(t *testing.T) {
	p := NewPool()
	if _, err := p.Resolve(""); !errors.Is(err, ErrNoSession) {
		t.Fatalf("empty pool: got %v, want ErrNoSession", err)
	}
}

func TestResolveAmbiguous(t *testing.T) {
	p := NewPool()
	if _, err := p.Add(&Session{name: "prod", sid: "aaaa1111bbbb"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Add(&Session{name: "staging", sid: "cccc2222dddd"}); err != nil {
		t.Fatal(err)
	}
	_, err := p.Resolve("")
	if !errors.Is(err, ErrAmbiguousTarget) {
		t.Fatalf("got %v, want ErrAmbiguousTarget", err)
	}
	if !strings.Contains(err.Error(), "prod") || !strings.Contains(err.Error(), "staging") {
		t.Fatalf("ambiguous error must list both aliases: %v", err)
	}
}

func TestResolveBySIDPrefix(t *testing.T) {
	p := NewPool()
	if _, err := p.Add(&Session{name: "lab", sid: "abcd1234efgh5678"}); err != nil {
		t.Fatal(err)
	}
	s, err := p.Resolve("abcd1234") // first HandleLen chars
	if err != nil {
		t.Fatalf("sid prefix resolve: %v", err)
	}
	if s.name != "lab" {
		t.Fatalf("resolved %q, want lab", s.name)
	}
}

func TestConnectExecRoundTrip(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var res proto.Result
	if err := c.Call(ctx, "exec", map[string]any{"target": "lab", "cmd": echoCmd(), "client": "test"}, &res); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hi") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
}

func TestConnectRetriesPairNotFound(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code, err := crypto.NewPairCode()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		// The agent prints its code before hello registers: Connect must
		// retry pair_not_found instead of failing on the first attempt.
		time.Sleep(600 * time.Millisecond)
		conn, info, err := wss.Hello(ctx, wss.HelloOptions{URL: r.URL(), Code: code, TTL: time.Hour, Options: fastOpts()})
		if err != nil {
			return
		}
		audit, _ := agentcore.NewAudit(filepath.Join(config.Home(), "agent-audit.log"))
		pol, _ := policy.New(policy.ModeAuto, io.Discard, nil)
		a, err := agentcore.New(agentcore.Options{
			Transport: conn, Policy: pol, Caps: testCaps(), Audit: audit,
			Secret: info.Session.HMACSecret(), TTL: time.Hour, Idle: time.Hour, HeartbeatInterval: time.Hour,
		})
		if err != nil {
			return
		}
		_ = a.Run(ctx)
		_ = audit.Close()
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-agentDone:
		case <-time.After(5 * time.Second):
		}
	})

	cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer ccancel()
	s, err := Connect(cctx, ConnectOptions{Code: code, Relay: r.URL(), WSS: fastOpts()})
	if err != nil {
		t.Fatalf("Connect should retry pair_not_found until hello registers: %v", err)
	}
	_ = s.Close()
}

func TestSessionExecSerializes(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	// Five concurrent commands must serialize: the agent's single-concurrency
	// gate (requirement 5.7) would reject "busy" if any overlapped.
	var wg sync.WaitGroup
	results := make([]proto.Result, 5)
	errs := make([]error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			errs[i] = c.Call(ctx, "exec", map[string]any{"target": "lab", "cmd": sleepCmd(), "client": "test"}, &results[i])
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("exec %d: %v", i, err)
		}
		if results[i].Rejected != "" {
			t.Fatalf("exec %d rejected (concurrency leak): %s", i, results[i].Rejected)
		}
	}
}

func TestResumeTransparentToExec(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	go func() {
		time.Sleep(150 * time.Millisecond)
		r.KillConn("client") // drop the daemon's relay connection mid-exec
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var res proto.Result
	if err := c.Call(ctx, "exec", map[string]any{"target": "lab", "cmd": sleepCmd(), "timeout": 10, "client": "test"}, &res); err != nil {
		t.Fatalf("exec across resume failed: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%q", res.ExitCode, res.Stderr)
	}
}

func TestStatusStale(t *testing.T) {
	s := &Session{
		name: "lab", sid: "abcd1234efgh", queue: NewQueue(MaxQueueDepth),
		lastHB: time.Now().Add(-4 * time.Minute), caps: caps.Capabilities{OS: "linux"},
	}
	if got := s.Status().State; got != "STALE" {
		t.Fatalf("state=%s, want STALE", got)
	}
}

func TestSharedPoolAcrossClients(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c1 := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c1, code, "lab", r.URL())

	c2 := dialDaemon(t) // a second harness/process shares the same daemon
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out struct {
		Sessions []SessionInfo `json:"sessions"`
	}
	if err := c2.Call(ctx, "ls", nil, &out); err != nil {
		t.Fatalf("ls: %v", err)
	}
	found := false
	for _, s := range out.Sessions {
		if s.Name == "lab" {
			found = true
		}
	}
	if !found {
		t.Fatalf("second client did not see the first client's session: %+v", out.Sessions)
	}
}

func TestIdleShutdown(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{IdleShutdown: 100 * time.Millisecond}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not exit after idle shutdown")
	}
}

func TestSocketPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket permissions; Windows uses a pipe DACL")
	}
	t.Setenv("TETHER_HOME", t.TempDir())
	ln, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	fi, err := os.Stat(Endpoint())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket perm = %04o, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Dir(Endpoint()))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("parent dir perm = %04o, want 0700", di.Mode().Perm())
	}
}

func TestConcurrentLaunchSingleDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TETHER_HOME", home)
	countFile := filepath.Join(home, "launch-count")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := spawnCommand
	spawnCommand = func() (*exec.Cmd, error) {
		cmd := exec.Command(exe, "-test.run=TestHelperProcess", "--", "daemon")
		cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "TETHER_LAUNCH_COUNT="+countFile)
		return cmd, nil
	}
	t.Cleanup(func() { spawnCommand = old })

	const n = 10
	clients := make([]*Client, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			clients[i], errs[i] = Ensure(context.Background())
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Ensure %d: %v", i, err)
		}
		clients[i].Close()
	}

	b, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatalf("no daemon launched: %v", err)
	}
	launched := len(strings.Split(strings.TrimSpace(string(b)), "\n"))
	if launched != 1 {
		t.Fatalf("launched %d daemons, want 1", launched)
	}

	// Stop the surviving daemon and wait for the endpoint to free.
	if c, err := Ensure(context.Background()); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.Call(ctx, "shutdown", nil, nil)
		cancel()
		c.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		conn, derr := Dial(ctx)
		cancel()
		if derr != nil {
			break
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("daemon did not stop")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// holdRPC calls the hold RPC and returns (token, expires_at).
func holdRPC(t *testing.T, c *Client, target, client string, ttlSec int) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	params := map[string]any{"target": target, "client": client}
	if ttlSec > 0 {
		params["ttl_sec"] = ttlSec
	}
	var out struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := c.Call(ctx, "hold", params, &out); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if out.Token == "" || out.ExpiresAt == "" {
		t.Fatalf("hold returned empty token/expires_at: %+v", out)
	}
	return out.Token, out.ExpiresAt
}

// releaseRPC calls the release RPC, requiring success (idempotent semantics).
func releaseRPC(t *testing.T, c *Client, target, token, client string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out struct {
		Released bool `json:"released"`
	}
	if err := c.Call(ctx, "release", map[string]any{"target": target, "token": token, "client": client}, &out); err != nil {
		t.Fatalf("release must not error (idempotent): %v", err)
	}
	return out.Released
}

// execAs runs echo as the given client against target.
func execAs(c *Client, target, client string) (proto.Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var res proto.Result
	err := c.Call(ctx, "exec", map[string]any{"target": target, "cmd": echoCmd(), "client": client}, &res)
	return res, err
}

func requireHeld(t *testing.T, err error) {
	t.Helper()
	var re *RPCError
	if !errors.As(err, &re) || re.Code != CodeHeld {
		t.Fatalf("got %v, want RPCError code %q", err, CodeHeld)
	}
}

func TestHoldBlocksOtherClient(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	holdRPC(t, c, "lab", "harness-A", 0)

	// B is rejected with code "held" before ever touching the queue.
	_, err := execAs(c, "lab", "harness-B")
	requireHeld(t, err)
	if !strings.Contains(err.Error(), "held by harness-A") {
		t.Fatalf("held message must name holder and expiry: %v", err)
	}
	// The holder's own exec runs normally.
	res, err := execAs(c, "lab", "harness-A")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("holder exec: err=%v exit=%d", err, res.ExitCode)
	}
	// ls exposes held_by / hold_expires_at while held.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out struct {
		Sessions []SessionInfo `json:"sessions"`
	}
	if err := c.Call(ctx, "ls", nil, &out); err != nil {
		t.Fatalf("ls: %v", err)
	}
	for _, s := range out.Sessions {
		if s.Name == "lab" {
			if s.HeldBy != "harness-A" || s.HoldExpiresAt == "" {
				t.Fatalf("ls held fields: %+v", s)
			}
			return
		}
	}
	t.Fatal("lab missing from ls")
}

func TestHoldExpiry(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	// Session-level short-TTL injection: no long sleeps (design §9.7 test note).
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := Connect(ctx, ConnectOptions{Code: code, Name: "lab", Relay: r.URL(), WSS: fastOpts()})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer s.Close()

	if _, err := s.acquireHold("harness-A", 30*time.Millisecond); err != nil {
		t.Fatalf("acquireHold: %v", err)
	}
	requireHeld(t, s.checkHold("harness-B"))

	time.Sleep(50 * time.Millisecond) // let the injected short TTL lapse
	if err := s.checkHold("harness-B"); err != nil {
		t.Fatalf("expired hold must auto-clear: %v", err)
	}
	ec, ecancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer ecancel()
	res, err := s.Exec(ec, proto.Command{Cmd: echoCmd(), Client: "harness-B"}, false)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("B exec after expiry: err=%v exit=%d", err, res.ExitCode)
	}
}

func TestReleaseIdempotent(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	// Release with no hold: released=false, no error.
	if releaseRPC(t, c, "lab", "", "harness-A") {
		t.Fatal("release on unheld target must be released=false")
	}
	token, _ := holdRPC(t, c, "lab", "harness-A", 0)
	// Neither token nor client matches: released=false, hold survives.
	if releaseRPC(t, c, "lab", "deadbeef", "harness-B") {
		t.Fatal("mismatched release must be released=false")
	}
	requireHeld(t, func() error { _, err := execAs(c, "lab", "harness-B"); return err }())
	// Matching token releases; a second identical release is a no-op.
	if !releaseRPC(t, c, "lab", token, "") {
		t.Fatal("token release must be released=true")
	}
	if releaseRPC(t, c, "lab", token, "") {
		t.Fatal("repeat release must be released=false")
	}
	// The holder may release without a token.
	holdRPC(t, c, "lab", "harness-A", 0)
	if !releaseRPC(t, c, "lab", "", "harness-A") {
		t.Fatal("holder release without token must be released=true")
	}
	if res, err := execAs(c, "lab", "harness-B"); err != nil || res.ExitCode != 0 {
		t.Fatalf("B exec after release: err=%v exit=%d", err, res.ExitCode)
	}
}

func TestHoldRenewSameClient(t *testing.T) {
	t.Setenv("TETHER_HOME", t.TempDir())
	r := stub.NewRelay(t)
	code := startAgent(t, r)
	c := startDaemon(t, Options{WSS: fastOpts()})
	connectSession(t, c, code, "lab", r.URL())

	token1, exp1 := holdRPC(t, c, "lab", "harness-A", 0) // default HoldDefaultTTL
	token2, exp2 := holdRPC(t, c, "lab", "harness-A", 600)
	if token2 == token1 {
		t.Fatal("renew must mint a fresh token")
	}
	e1, err := time.Parse(time.RFC3339, exp1)
	if err != nil {
		t.Fatal(err)
	}
	e2, err := time.Parse(time.RFC3339, exp2)
	if err != nil {
		t.Fatal(err)
	}
	if !e2.After(e1) {
		t.Fatalf("renew must extend expiry: %s then %s", exp1, exp2)
	}
	// The old token no longer releases the renewed hold.
	if releaseRPC(t, c, "lab", token1, "") {
		t.Fatal("stale token must be released=false after renew")
	}
	requireHeld(t, func() error { _, err := execAs(c, "lab", "harness-B"); return err }())
	// TTL above HoldMaxTTL is truncated (design §9.7).
	_, exp3 := holdRPC(t, c, "lab", "harness-A", int((2 * HoldMaxTTL).Seconds()))
	e3, err := time.Parse(time.RFC3339, exp3)
	if err != nil {
		t.Fatal(err)
	}
	if e3.After(time.Now().Add(HoldMaxTTL + 5*time.Second)) {
		t.Fatalf("ttl must be truncated to HoldMaxTTL, got expiry %s", exp3)
	}
	if !releaseRPC(t, c, "lab", "", "harness-A") {
		t.Fatal("holder release must succeed")
	}
}

// TestHelperProcess is the spawned daemon entry point for the concurrent-launch
// test. It is inert during a normal test run.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) > 0 && args[0] == "daemon" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// OnReady records a successful bind: only the daemon that wins the
		// endpoint race counts, so losers (Windows pipe atomicity) do not.
		_ = Run(ctx, Options{OnReady: func() {
			if cf := os.Getenv("TETHER_LAUNCH_COUNT"); cf != "" {
				if f, err := os.OpenFile(cf, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
					_, _ = f.WriteString("ready\n")
					_ = f.Close()
				}
			}
		}})
		os.Exit(0)
	}
	os.Exit(0)
}
