package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/proto"
)

func swapInputSeams(t *testing.T, cp caps.Capabilities, call func(map[string]any, *proto.InputResult) error) (*int, *int) {
	t.Helper()
	ensures, calls := 0, 0
	oe, or, oc, ok := inputEnsure, inputResolve, inputCaps, inputCall
	a, b := net.Pipe()
	t.Cleanup(func() { _ = b.Close() })
	inputEnsure = func(context.Context) (*daemon.Client, int) { ensures++; return daemon.NewClient(a), ExitOK }
	inputResolve = func(context.Context, *daemon.Client, string) (string, int) { return "lab", ExitOK }
	inputCaps = func(context.Context, *daemon.Client, string) (caps.Capabilities, error) { return cp, nil }
	inputCall = func(_ context.Context, _ *daemon.Client, p map[string]any, out *proto.InputResult) error {
		calls++
		return call(p, out)
	}
	t.Cleanup(func() { inputEnsure, inputResolve, inputCaps, inputCall = oe, or, oc, ok })
	return &ensures, &calls
}

func supportedInputCaps() caps.Capabilities {
	return caps.Capabilities{Input: hid.Support{Supported: true, Backend: "fake"}}
}

func TestInputSyntaxErrorLocal(t *testing.T) {
	ensures, calls := swapInputSeams(t, supportedInputCaps(), func(map[string]any, *proto.InputResult) error { return nil })
	if code := runInput(context.Background(), []string{"--", "key:bogus"}); code != ExitUsage {
		t.Fatalf("syntax code=%d want 2", code)
	}
	if *ensures != 0 || *calls != 0 {
		t.Fatalf("syntax error must stay local: ensures=%d calls=%d", *ensures, *calls)
	}
	if code := runInput(context.Background(), []string{"key:a"}); code != ExitUsage {
		t.Fatalf("missing -- code=%d want 2", code)
	}
}

func TestInputPrecheckNoRPC(t *testing.T) {
	cp := supportedInputCaps()
	cp.Input = hid.Support{Supported: false, Reason: "wayland_unsupported"}
	_, calls := swapInputSeams(t, cp, func(map[string]any, *proto.InputResult) error { return nil })
	if code := runInput(context.Background(), []string{"--", "key:a"}); code != ExitRejected {
		t.Fatalf("precheck code=%d want 7", code)
	}
	if *calls != 0 {
		t.Fatalf("precheck must not call RPC: %d", *calls)
	}
}

func TestInputJSONSchema(t *testing.T) {
	_, calls := swapInputSeams(t, supportedInputCaps(), func(_ map[string]any, out *proto.InputResult) error {
		*out = proto.InputResult{Injected: 4, ExitCode: 0}
		return nil
	})
	out := captureStdout(t, func() {
		if code := runInput(context.Background(), []string{"--json", "--", "key:ctrl+a"}); code != ExitOK {
			t.Errorf("code=%d", code)
		}
	})
	if *calls != 1 {
		t.Fatalf("calls=%d", *calls)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("json: %v (%s)", err, out)
	}
	if m["injected"] != float64(4) || m["exit"] != float64(0) {
		t.Fatalf("json schema: %s", out)
	}
}

func TestInputRejectedExit7(t *testing.T) {
	swapInputSeams(t, supportedInputCaps(), func(_ map[string]any, out *proto.InputResult) error {
		*out = proto.InputResult{Rejected: "policy_readonly", ExitCode: -1}
		return nil
	})
	if code := runInput(context.Background(), []string{"--", "key:a"}); code != ExitRejected {
		t.Fatalf("rejected code=%d want 7", code)
	}
}

func TestInputMidFailureExit1(t *testing.T) {
	swapInputSeams(t, supportedInputCaps(), func(_ map[string]any, out *proto.InputResult) error {
		*out = proto.InputResult{Injected: 2, ExitCode: 1}
		return nil
	})
	if code := runInput(context.Background(), []string{"--", "key:a", "key:b", "key:c"}); code != 1 {
		t.Fatalf("mid-failure code=%d want 1", code)
	}
}
