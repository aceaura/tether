package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/screencap"
)

func screenResult(raw []byte) proto.ScreenResult {
	sum := sha256.Sum256(raw)
	return proto.ScreenResult{
		PNG: base64.StdEncoding.EncodeToString(raw), SHA256: hex.EncodeToString(sum[:]),
		Width: 4, Height: 2, Monitor: 0,
	}
}

func TestDecodeScreenIntegrity(t *testing.T) {
	raw := []byte{0x89, 'P', 'N', 'G', 9}
	if _, code := decodeScreen(screenResult(raw)); code != ExitOK {
		t.Fatalf("valid image code=%d", code)
	}
	bad := screenResult(raw)
	bad.SHA256 = strings.Repeat("0", 64)
	if _, code := decodeScreen(bad); code != ExitIntegrity {
		t.Fatalf("sha tamper code=%d want 10", code)
	}
	bad = screenResult(raw)
	bad.PNG = "!!!not-base64!!!"
	if _, code := decodeScreen(bad); code != ExitIntegrity {
		t.Fatalf("base64 tamper code=%d want 10", code)
	}
}

func TestWriteScreenPNGAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	raw := []byte{1, 2, 3}
	if err := writeScreenPNG(raw, path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(raw) {
		t.Fatalf("content: %v %v", got, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp residue: %v", entries)
	}
	// Failure path: target dir does not exist → error, no temp anywhere.
	if err := writeScreenPNG(raw, filepath.Join(dir, "missing", "x.png")); err == nil {
		t.Fatal("missing dir must fail")
	}
	entries, _ = os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp residue after failure: %v", entries)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	os.Stdout = old
	return <-done
}

func swapScreenSeams(t *testing.T, cp caps.Capabilities, call func(map[string]any, *proto.ScreenResult) error) *int {
	t.Helper()
	calls := 0
	oe, or, oc, ok := screenEnsure, screenResolve, screenCaps, screenCall
	a, b := net.Pipe()
	t.Cleanup(func() { _ = b.Close() })
	screenEnsure = func(context.Context) (*daemon.Client, int) { return daemon.NewClient(a), ExitOK }
	screenResolve = func(context.Context, *daemon.Client, string) (string, int) { return "lab", ExitOK }
	screenCaps = func(context.Context, *daemon.Client, string) (caps.Capabilities, error) { return cp, nil }
	screenCall = func(_ context.Context, _ *daemon.Client, p map[string]any, out *proto.ScreenResult) error {
		calls++
		return call(p, out)
	}
	t.Cleanup(func() { screenEnsure, screenResolve, screenCaps, screenCall = oe, or, oc, ok })
	return &calls
}

func supportedScreenCaps() caps.Capabilities {
	return caps.Capabilities{Screen: caps.ScreenSupport{
		Support:  hid.Support{Supported: true, Backend: "fake"},
		Monitors: []screencap.Monitor{{Index: 0, W: 4, H: 2, Primary: true}},
	}}
}

func TestRunScreenPrecheckNoRPC(t *testing.T) {
	cp := supportedScreenCaps()
	cp.Screen.Supported = false
	cp.Screen.Reason = "no_display"
	calls := swapScreenSeams(t, cp, func(map[string]any, *proto.ScreenResult) error { return nil })
	if code := runScreen(context.Background(), nil); code != ExitRejected {
		t.Fatalf("precheck code=%d want 7", code)
	}
	if *calls != 0 {
		t.Fatalf("precheck must not call RPC, calls=%d", *calls)
	}
}

func TestRunScreenJSONAndDefaultName(t *testing.T) {
	raw := []byte{0x89, 'P', 'N', 'G', 1}
	calls := swapScreenSeams(t, supportedScreenCaps(), func(_ map[string]any, out *proto.ScreenResult) error {
		*out = screenResult(raw)
		return nil
	})
	dir := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })

	out := captureStdout(t, func() {
		if code := runScreen(context.Background(), []string{"--json"}); code != ExitOK {
			t.Errorf("code=%d", code)
		}
	})
	if *calls != 1 {
		t.Fatalf("calls=%d", *calls)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(out), &meta); err != nil {
		t.Fatalf("json output: %v (%s)", err, out)
	}
	for _, k := range []string{"path", "bytes", "sha256", "width", "height", "monitor", "level"} {
		if _, ok := meta[k]; !ok {
			t.Fatalf("json missing %s: %s", k, out)
		}
	}
	name, _ := meta["path"].(string)
	if !strings.HasPrefix(filepath.Base(name), "tether-screen-") || !strings.HasSuffix(name, ".png") {
		t.Fatalf("default name shape: %s", name)
	}
	if b, err := os.ReadFile(name); err != nil || string(b) != string(raw) {
		t.Fatalf("written file: %v", err)
	}
}

func TestRunScreenLevelValidationNoRPC(t *testing.T) {
	calls := swapScreenSeams(t, supportedScreenCaps(), func(map[string]any, *proto.ScreenResult) error { return nil })
	for _, args := range [][]string{{"--level", "4"}, {"--level", "-1"}} {
		if code := runScreen(context.Background(), args); code != ExitUsage {
			t.Fatalf("%v: code=%d want 2", args, code)
		}
	}
	if *calls != 0 {
		t.Fatalf("invalid level must not call RPC, calls=%d", *calls)
	}
}

func TestRunScreenLevelEcho(t *testing.T) {
	raw := []byte{0x89, 'P', 'N', 'G', 2}
	var gotParams map[string]any
	swapScreenSeams(t, supportedScreenCaps(), func(p map[string]any, out *proto.ScreenResult) error {
		gotParams = p
		r := screenResult(raw)
		r.Level = 2
		*out = r
		return nil
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "lv2.png")
	out := captureStdout(t, func() {
		if code := runScreen(context.Background(), []string{"--level", "2", "--o", path, "--json"}); code != ExitOK {
			t.Errorf("code=%d", code)
		}
	})
	if gotParams["level"] != 2 {
		t.Fatalf("level param not sent: %v", gotParams)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(out), &meta); err != nil {
		t.Fatalf("json: %v (%s)", err, out)
	}
	if meta["level"] != float64(2) {
		t.Fatalf("json level must echo agent result: %s", out)
	}
}

func TestRunScreenIntegrityNoFile(t *testing.T) {
	raw := []byte{1, 2, 3}
	swapScreenSeams(t, supportedScreenCaps(), func(_ map[string]any, out *proto.ScreenResult) error {
		r := screenResult(raw)
		r.SHA256 = strings.Repeat("f", 64)
		*out = r
		return nil
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "x.png")
	if code := runScreen(context.Background(), []string{"--o", path}); code != ExitIntegrity {
		t.Fatalf("code=%d want 10", code)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("integrity failure must write nothing: %v", entries)
	}
}
