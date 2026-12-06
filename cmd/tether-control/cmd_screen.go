package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/proto"
)

// Seams so tests can fake the daemon without a live socket.
var (
	screenEnsure  = ensureClient
	screenResolve = resolveTarget
	screenCaps    = fetchCaps
	screenCall    = callScreen
)

func fetchCaps(ctx context.Context, c *daemon.Client, target string) (caps.Capabilities, error) {
	var cp caps.Capabilities
	err := c.Call(ctx, "info", map[string]any{"target": target}, &cp)
	return cp, err
}

func callScreen(ctx context.Context, c *daemon.Client, params map[string]any, out *proto.ScreenResult) error {
	return c.Call(ctx, "screen", params, out)
}

func runScreen(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("screen", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
	monitor := fs.Int("monitor", 0, "monitor index (see tether-control info)")
	level := fs.Int("level", 0, "quality level 0..3 (higher = larger, max 4MiB)")
	out := fs.String("o", "", "output PNG path (default tether-screen-<unixts>.png)")
	asJSON := fs.Bool("json", false, "print metadata as JSON")
	if helpRequested(fs, args) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if *level < 0 || *level > proto.MaxScreenLevel {
		fmt.Fprintf(os.Stderr, "tether-control screen: -level must be 0..%d\n", proto.MaxScreenLevel)
		return ExitUsage
	}

	c, ec := screenEnsure(ctx)
	if ec != ExitOK {
		return ec
	}
	defer c.Close()
	t, ec := screenResolve(ctx, c, *target)
	if ec != ExitOK {
		return ec
	}
	cp, err := screenCaps(ctx, c, t)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	if !cp.Screen.Supported {
		fmt.Fprintf(os.Stderr, "tether-control screen: unsupported on remote: %s\n", reasonOrDash(cp.Screen.Reason))
		return ExitRejected
	}

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(proto.MaxOpTimeout)*time.Second+daemon.ResultWaitBuffer+daemon.RPCTimeout)
	defer cancel()
	var res proto.ScreenResult
	if err := screenCall(callCtx, c, map[string]any{"target": t, "monitor": *monitor, "level": *level, "client": clientID()}, &res); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	if res.Rejected != "" {
		fmt.Fprintf(os.Stderr, "tether-control screen: rejected: %s\n", res.Rejected)
		return ExitRejected
	}

	path := *out
	if path == "" {
		path = fmt.Sprintf("tether-screen-%d.png", time.Now().Unix())
	}
	raw, code := decodeScreen(res)
	if code != ExitOK {
		return code
	}
	if err := writeScreenPNG(raw, path); err != nil {
		fmt.Fprintf(os.Stderr, "tether-control screen: write %s: %v\n", path, err)
		return ExitIO
	}
	if *asJSON {
		printJSON(map[string]any{
			"path": path, "bytes": len(raw), "sha256": res.SHA256,
			"width": res.Width, "height": res.Height, "monitor": res.Monitor, "level": res.Level,
		})
	} else {
		fmt.Printf("%s (%d bytes, %dx%d, monitor %d, level %d)\n", path, len(raw), res.Width, res.Height, res.Monitor, res.Level)
	}
	return ExitOK
}

// decodeScreen verifies base64 and the sha256 integrity contract; a mismatch
// exits 10 and nothing is written (requirement 1.2/1.3).
func decodeScreen(res proto.ScreenResult) ([]byte, int) {
	raw, err := base64.StdEncoding.DecodeString(res.PNG)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tether-control screen: integrity: bad base64: %v\n", err)
		return nil, ExitIntegrity
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != res.SHA256 {
		fmt.Fprintln(os.Stderr, "tether-control screen: integrity mismatch (sha256); file not written")
		return nil, ExitIntegrity
	}
	return raw, ExitOK
}

// writeScreenPNG writes atomically: temp file in the target directory, then
// rename. Any failure removes the temp file (requirement 6.3).
func writeScreenPNG(raw []byte, path string) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tether-screen-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(raw); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func reasonOrDash(r string) string {
	if r == "" {
		return "unknown"
	}
	return r
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}
