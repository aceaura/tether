package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/policy"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/transport"
)

const testSecret = "test-hmac-secret"

// fakeTransport is an in-process relay: Send records envelopes, Recv blocks
// on a feed channel until Close or ctx cancellation.
type fakeTransport struct {
	mu     sync.Mutex
	out    []transport.Envelope
	feed   chan transport.Envelope
	closed chan struct{}
	once   sync.Once
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{
		feed:   make(chan transport.Envelope, 16),
		closed: make(chan struct{}),
	}
}

func (f *fakeTransport) Send(_ context.Context, e transport.Envelope) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.closed:
		return transport.ErrClosed
	default:
	}
	f.out = append(f.out, e)
	return nil
}

func (f *fakeTransport) Recv(ctx context.Context) (transport.Envelope, error) {
	select {
	case e := <-f.feed:
		return e, nil
	case <-f.closed:
		return transport.Envelope{}, transport.ErrClosed
	case <-ctx.Done():
		return transport.Envelope{}, ctx.Err()
	}
}

func (f *fakeTransport) SessionID() string { return "sid-test" }

func (f *fakeTransport) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeTransport) sent() []transport.Envelope {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]transport.Envelope(nil), f.out...)
}

func (f *fakeTransport) feedCmd(t *testing.T, c proto.Command) {
	t.Helper()
	proto.SignCommand(testSecret, &c)
	body, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	f.feed <- transport.Envelope{Kind: transport.KindCmd, Body: body}
}

// testShell returns a real, minimal shell available on this platform.
func testShell(t *testing.T) caps.Shell {
	t.Helper()
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		return caps.Shell{Name: "cmd", Family: caps.FamilyCmd,
			Path: filepath.Join(root, "System32", "cmd.exe"), Default: true}
	}
	return caps.Shell{Name: "sh", Family: caps.FamilyPOSIX, Path: "/bin/sh", Default: true}
}

func testCaps(t *testing.T) caps.Capabilities {
	sh := testShell(t)
	return caps.Capabilities{
		OS: runtime.GOOS, Arch: runtime.GOARCH,
		User: "tester", Hostname: "testhost",
		Shells: []caps.Shell{sh}, ShellDefault: sh.Name,
		AgentVersion: "test",
	}
}

func echoCmd() string { return "echo hi" }

func appendCmd(path string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`echo x>>"%s"`, path)
	}
	return fmt.Sprintf(`echo x >> '%s'`, path)
}

func sleepCmd() string {
	if runtime.GOOS == "windows" {
		return "ping -n 3 127.0.0.1 >NUL"
	}
	return "sleep 1"
}

func envCmd() string {
	if runtime.GOOS == "windows" {
		return "set"
	}
	return "env"
}

func bigOutputCmd() string {
	line := strings.Repeat("a", 90)
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`for /l %%i in (1,1,1200) do @echo %s`, line)
	}
	return fmt.Sprintf(`i=0; while [ $i -lt 1200 ]; do echo %s; i=$((i+1)); done`, line)
}

func newTestAgent(t *testing.T, tr *fakeTransport, mode policy.Mode, opt func(*Options)) (*Agent, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("TETHER_HOME", home)
	auditPath := filepath.Join(home, "audit.log")
	audit, err := NewAudit(auditPath)
	if err != nil {
		t.Fatalf("NewAudit: %v", err)
	}
	t.Cleanup(func() { _ = audit.Close() })
	pol, err := policy.New(mode, io.Discard, nil)
	if err != nil {
		t.Fatalf("policy.New: %v", err)
	}
	o := Options{
		Transport: tr, Policy: pol, Caps: testCaps(t), Audit: audit,
		Secret: testSecret,
		TTL:    time.Hour, Idle: time.Hour, HeartbeatInterval: time.Hour,
	}
	if opt != nil {
		opt(&o)
	}
	a, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return a, auditPath
}

func auditContent(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	return string(b)
}

func cmd(id, cmdStr string) proto.Command {
	return proto.Command{ID: id, TS: time.Now().Unix(), Cmd: cmdStr, Timeout: 30}
}

func TestHandleCommandHappyPath(t *testing.T) {
	tr := newFakeTransport()
	a, auditPath := newTestAgent(t, tr, policy.ModeAuto, nil)
	res := a.handleCommand(context.Background(), signed(cmd(proto.NewID(), echoCmd())))
	if res.ID == "" {
		t.Fatal("command dropped")
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%q", res.ExitCode, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "hi") {
		t.Fatalf("stdout=%q", res.Stdout)
	}
	if !proto.VerifyResult(testSecret, res) {
		t.Fatal("result signature invalid")
	}
	if !strings.Contains(auditContent(t, auditPath), "EXEC id="+res.ID) {
		t.Fatal("audit missing EXEC line")
	}
}

func signed(c proto.Command) proto.Command {
	proto.SignCommand(testSecret, &c)
	return c
}

func TestDedupeBeforeExec(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	countFile := filepath.Join(t.TempDir(), "count.txt")
	c := signed(cmd(proto.NewID(), appendCmd(countFile)))
	r1 := a.handleCommand(context.Background(), c)
	r2 := a.handleCommand(context.Background(), c)
	if r1.ID == "" {
		t.Fatal("first delivery dropped")
	}
	if r2.ID != "" {
		t.Fatal("duplicate delivery was not dropped")
	}
	b, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.TrimSpace(string(b)), "x"); n != 1 {
		t.Fatalf("command executed %d times, want 1", n)
	}
}

func TestBusyRejectsSecond(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	done := make(chan proto.Result, 1)
	go func() {
		done <- a.handleCommand(context.Background(), signed(cmd("slow-id", sleepCmd())))
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if id, _ := a.runningID.Load().(string); id == "slow-id" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slow command never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	res := a.handleCommand(context.Background(), signed(cmd(proto.NewID(), echoCmd())))
	if !strings.Contains(res.Rejected, "busy") || !strings.Contains(res.Rejected, "slow-id") {
		t.Fatalf("rejected=%q, want busy mentioning slow-id", res.Rejected)
	}
	<-done
}

func TestUnknownShellRejected(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	c := cmd(proto.NewID(), echoCmd())
	c.Shell = "nosuch"
	res := a.handleCommand(context.Background(), signed(c))
	if res.Rejected == "" {
		t.Fatal("unknown shell was not rejected")
	}
	if !strings.Contains(res.Rejected, "nosuch") || !strings.Contains(res.Rejected, testShell(t).Name) {
		t.Fatalf("rejected=%q, want unknown name plus available candidates", res.Rejected)
	}
}

func TestShellDefaultUsed(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	res := a.handleCommand(context.Background(), signed(cmd(proto.NewID(), echoCmd())))
	if res.Shell != a.caps.ShellDefault {
		t.Fatalf("Result.Shell=%q, want default %q", res.Shell, a.caps.ShellDefault)
	}
}

func TestBadCwdRejected(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	c := cmd(proto.NewID(), echoCmd())
	c.Cwd = filepath.Join(t.TempDir(), "does-not-exist")
	res := a.handleCommand(context.Background(), signed(c))
	if res.Rejected == "" {
		t.Fatal("bad cwd was not rejected")
	}
	if !strings.Contains(res.Rejected, "does-not-exist") {
		t.Fatalf("rejected=%q", res.Rejected)
	}
}

func TestPolicyRejectWritesAudit(t *testing.T) {
	tr := newFakeTransport()
	a, auditPath := newTestAgent(t, tr, policy.ModeReadonly, nil)
	res := a.handleCommand(context.Background(), signed(cmd(proto.NewID(), "rm -rf /tmp/tether-test-nope")))
	if res.Rejected == "" {
		t.Fatal("readonly policy did not reject rm")
	}
	audit := auditContent(t, auditPath)
	if !strings.Contains(audit, "REJECTED id="+res.ID) || !strings.Contains(audit, res.Rejected) {
		t.Fatalf("audit missing REJECTED line with reason; got:\n%s", audit)
	}
}

func TestLargeOutputSpillsToFile(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	res := a.handleCommand(context.Background(), signed(cmd(proto.NewID(), bigOutputCmd())))
	if res.Rejected != "" || res.ExitCode != 0 {
		t.Fatalf("rejected=%q exit=%d stderr=%q", res.Rejected, res.ExitCode, res.Stderr)
	}
	if !res.Truncated {
		t.Fatalf("output not truncated: stdout=%dB stderr=%dB", len(res.Stdout), len(res.Stderr))
	}
	if res.FullOutput == "" {
		t.Fatal("FullOutput not set")
	}
	b, err := os.ReadFile(res.FullOutput)
	if err != nil {
		t.Fatalf("full output file: %v", err)
	}
	if len(b) <= proto.MaxOutputBytes {
		t.Fatalf("full output only %d bytes, want > %d", len(b), proto.MaxOutputBytes)
	}
	if n := strings.Count(string(b), strings.Repeat("a", 90)); n != 1200 {
		t.Fatalf("full output has %d lines, want 1200 (content incomplete)", n)
	}
}

func runUntilExit(t *testing.T, a *Agent) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not exit in time")
	}
}

func byeReason(t *testing.T, tr *fakeTransport) string {
	t.Helper()
	for _, e := range tr.sent() {
		if e.Kind != transport.KindCtrl {
			continue
		}
		var c proto.Ctrl
		if err := json.Unmarshal(e.Body, &c); err != nil {
			continue
		}
		if c.Type != "bye" {
			continue
		}
		if err := proto.VerifyCtrl(testSecret, c); err != nil {
			t.Fatalf("bye signature invalid: %v", err)
		}
		var data map[string]string
		if err := json.Unmarshal(c.Data, &data); err != nil {
			t.Fatalf("bye data: %v", err)
		}
		return data["reason"]
	}
	return ""
}

func TestTTLExpiryEmitsBye(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, func(o *Options) { o.TTL = 200 * time.Millisecond })
	runUntilExit(t, a)
	if r := byeReason(t, tr); r != "ttl_expired" {
		t.Fatalf("bye reason=%q, want ttl_expired", r)
	}
}

func TestIdleExpiryEmitsBye(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, func(o *Options) { o.Idle = 200 * time.Millisecond })
	runUntilExit(t, a)
	if r := byeReason(t, tr); r != "idle_timeout" {
		t.Fatalf("bye reason=%q, want idle_timeout", r)
	}
}

func TestCleanupKeepsAudit(t *testing.T) {
	tr := newFakeTransport()
	a, auditPath := newTestAgent(t, tr, policy.ModeAuto, func(o *Options) { o.TTL = 200 * time.Millisecond })
	sessDir := a.sessDir
	runUntilExit(t, a)
	if _, err := os.Stat(sessDir); !os.IsNotExist(err) {
		t.Fatalf("session dir still present after cleanup (err=%v)", err)
	}
	if _, err := os.Stat(auditPath); err != nil {
		t.Fatalf("audit log removed by cleanup: %v", err)
	}
	if !strings.Contains(auditContent(t, auditPath), "STOP") {
		t.Fatal("audit missing STOP line")
	}
}

func TestHeartbeatInterval(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, func(o *Options) { o.HeartbeatInterval = 50 * time.Millisecond })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	time.Sleep(250 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	var hbs []proto.Heartbeat
	for _, e := range tr.sent() {
		if e.Kind != transport.KindHB {
			continue
		}
		var h proto.Heartbeat
		if err := json.Unmarshal(e.Body, &h); err != nil {
			t.Fatal(err)
		}
		hbs = append(hbs, h)
	}
	if len(hbs) < 2 {
		t.Fatalf("got %d heartbeats in 250ms at 50ms interval, want >=2", len(hbs))
	}
	for _, h := range hbs {
		if h.ID != "heartbeat" {
			t.Fatalf("heartbeat ID=%q", h.ID)
		}
		if h.TTLLeftS <= 0 {
			t.Fatalf("TTLLeftS=%d", h.TTLLeftS)
		}
		if !proto.VerifyHeartbeat(testSecret, h) {
			t.Fatal("heartbeat signature invalid")
		}
	}
}

func TestScrubEnvInChild(t *testing.T) {
	for _, k := range []string{"TETHER_SECRET", "TETHER_SECRET_FILE", "TETHER_PAIR_CODE", "TETHER_RELAY_URL"} {
		t.Setenv(k, "leak-canary-"+k)
	}
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	res := a.handleCommand(context.Background(), signed(cmd(proto.NewID(), envCmd())))
	if res.ExitCode != 0 {
		t.Fatalf("env exit=%d stderr=%q", res.ExitCode, res.Stderr)
	}
	combined := res.Stdout + res.Stderr
	for _, k := range []string{"TETHER_SECRET", "TETHER_SECRET_FILE", "TETHER_PAIR_CODE", "TETHER_RELAY_URL"} {
		if strings.Contains(strings.ToUpper(combined), k) {
			t.Fatalf("child env leaked %s", k)
		}
	}
	if strings.Contains(combined, "leak-canary") {
		t.Fatal("child env leaked a canary value")
	}
}

func TestBadSignatureDropped(t *testing.T) {
	tr := newFakeTransport()
	a, auditPath := newTestAgent(t, tr, policy.ModeAuto, nil)
	c := cmd(proto.NewID(), echoCmd())
	c.Sig = "deadbeef"
	res := a.handleCommand(context.Background(), c)
	if res.ID != "" {
		t.Fatal("bad-signature command was not dropped")
	}
	if !strings.Contains(auditContent(t, auditPath), "REJECTED") {
		t.Fatal("audit missing REJECTED line for bad signature")
	}
}

func TestPeerByeExits(t *testing.T) {
	tr := newFakeTransport()
	a, _ := newTestAgent(t, tr, policy.ModeAuto, nil)
	ctrl := proto.Ctrl{ID: proto.NewID(), TS: time.Now().Unix(), Type: "bye"}
	proto.SignCtrl(testSecret, &ctrl)
	body, _ := json.Marshal(ctrl)
	tr.feed <- transport.Envelope{Kind: transport.KindCtrl, Body: body}
	runUntilExit(t, a)
	if r := byeReason(t, tr); r != "peer_bye" {
		t.Fatalf("bye reason=%q, want peer_bye", r)
	}
}
