//go:build e2e

// Package e2e runs the real binaries end to end: tether-relay + tether-agent
// over a real WebSocket, driven by the wss client API (MVP acceptance and
// task 17: the line protocol works against the self-hosted relay, not only
// the in-process stub).
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/transport/wss"
)

var (
	relayBin  string
	agentBin  string
	cliBin    string
	daemonBin string
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tether-e2e-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)
	root, _ := filepath.Abs("../..")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	relayBin = filepath.Join(dir, "tether-relay"+ext)
	agentBin = filepath.Join(dir, "tether-agent"+ext)
	cliBin = filepath.Join(dir, "tether-control"+ext)
	daemonBin = filepath.Join(dir, "tether-control-daemon"+ext)
	for _, b := range []struct{ out, pkg string }{
		{relayBin, "./cmd/tether-relay"},
		{agentBin, "./cmd/tether-agent"},
		{cliBin, "./cmd/tether-control"},
		{daemonBin, "./cmd/tether-control-daemon"},
	} {
		cmd := exec.Command("go", "build", "-o", b.out, b.pkg)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "build %s: %v\n%s", b.pkg, err, out)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

func startRelay(t *testing.T) string {
	t.Helper()
	addr := freeAddr(t)
	cmd := exec.Command(relayBin, "-listen", addr)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			return addr
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay never came up on %s", addr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

var pairCodeRe = regexp.MustCompile(`PAIR CODE:\s+([0-9A-Z]{4}-[0-9A-Z]{4})`)

// startAgent launches tether-agent with policy=auto and returns the pair
// code printed on its terminal plus a stop function.
func startAgent(t *testing.T, addr string) string {
	t.Helper()
	return startAgentOpts(t, addr, "auto", nil)
}

// startAgentOpts is startAgent with a policy override and extra env entries
// (e.g. DISPLAY= to simulate a headless agent).
func startAgentOpts(t *testing.T, addr, policy string, env []string) string {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(agentBin, "-relay", "ws://"+addr, "-policy", policy,
		"-ttl", "90s", "-idle", "60s")
	cmd.Env = append(os.Environ(), "TETHER_HOME="+home)
	cmd.Env = append(cmd.Env, env...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	codeCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if m := pairCodeRe.FindStringSubmatch(sc.Text()); m != nil {
				codeCh <- m[1]
				return
			}
		}
	}()
	select {
	case code := <-codeCh:
		return code
	case <-time.After(15 * time.Second):
		t.Fatal("agent never printed a pair code")
		return ""
	}
}

func recvCtrl(t *testing.T, ctx context.Context, conn *wss.Conn, wantType string) proto.Ctrl {
	t.Helper()
	for {
		e, err := conn.Recv(ctx)
		if err != nil {
			t.Fatalf("recv waiting for ctrl %s: %v", wantType, err)
		}
		if e.Kind != transport.KindCtrl {
			continue
		}
		var c proto.Ctrl
		if err := json.Unmarshal(e.Body, &c); err != nil {
			t.Fatalf("ctrl unmarshal: %v", err)
		}
		if c.Type == wantType {
			return c
		}
	}
}

func TestRelayAgentFullChain(t *testing.T) {
	addr := startRelay(t)
	code := startAgent(t, addr)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// The agent prints the code before its hello reaches the relay; retry
	// pair_not_found briefly instead of racing the registration.
	var conn *wss.Conn
	var info wss.PairedInfo
	deadline := time.Now().Add(10 * time.Second)
	for {
		var err error
		conn, info, err = wss.Pair(ctx, wss.PairOptions{URL: "ws://" + addr, Code: code})
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "pair_not_found") || time.Now().After(deadline) {
			t.Fatalf("pair: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	defer conn.Close()
	secret := info.Session.HMACSecret()

	// caps round trip
	req := proto.Ctrl{ID: proto.NewID(), TS: time.Now().Unix(), Type: "caps_request"}
	proto.SignCtrl(secret, &req)
	body, _ := json.Marshal(req)
	if err := conn.Send(ctx, transport.Envelope{Kind: transport.KindCtrl, Body: body}); err != nil {
		t.Fatal(err)
	}
	capsCtrl := recvCtrl(t, ctx, conn, "caps")
	if err := proto.VerifyCtrl(secret, capsCtrl); err != nil {
		t.Fatalf("caps signature: %v", err)
	}
	if !strings.Contains(string(capsCtrl.Data), "shell_default") {
		t.Fatalf("caps payload missing shell_default: %s", capsCtrl.Data)
	}

	// command round trip
	c := proto.Command{ID: proto.NewID(), TS: time.Now().Unix(),
		Cmd: "echo hello-e2e", Client: "e2e", Timeout: 30}
	proto.SignCommand(secret, &c)
	body, _ = json.Marshal(c)
	if err := conn.Send(ctx, transport.Envelope{Kind: transport.KindCmd, Body: body}); err != nil {
		t.Fatal(err)
	}
	var res proto.Result
	for {
		e, err := conn.Recv(ctx)
		if err != nil {
			t.Fatalf("recv result: %v", err)
		}
		if e.Kind != transport.KindRes {
			continue
		}
		if err := json.Unmarshal(e.Body, &res); err != nil {
			t.Fatal(err)
		}
		if res.ID == c.ID {
			break
		}
	}
	if !proto.VerifyResult(secret, res) {
		t.Fatal("result signature invalid")
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hello-e2e") {
		t.Fatalf("exit=%d stdout=%q stderr=%q rejected=%q", res.ExitCode, res.Stdout, res.Stderr, res.Rejected)
	}

	// client-initiated bye ends the session
	bye := proto.Ctrl{ID: proto.NewID(), TS: time.Now().Unix(), Type: "bye"}
	proto.SignCtrl(secret, &bye)
	body, _ = json.Marshal(bye)
	if err := conn.Send(ctx, transport.Envelope{Kind: transport.KindCtrl, Body: body}); err != nil {
		t.Fatal(err)
	}
}

func TestWrongPairCodeRejected(t *testing.T) {
	addr := startRelay(t)
	_ = startAgent(t, addr)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, err := wss.Pair(ctx, wss.PairOptions{URL: "ws://" + addr, Code: "0000-0000"})
	if err == nil {
		t.Fatal("pairing with a wrong code succeeded")
	}
}
