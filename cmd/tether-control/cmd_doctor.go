package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/daemon"
	"github.com/coder/websocket"
)

// runDoctor performs the eight diagnostic checks of requirement 12.2, printing
// OK/FAIL with a concrete reason for each. A help request prints the usage and
// exits 0 without running any check.
func runDoctor(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	if helpRequested(fs, args) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if len(fs.Args()) != 0 {
		fmt.Fprintln(os.Stderr, "usage: tether-control doctor")
		return ExitUsage
	}
	failures := 0
	check := func(name string, ok bool, detail string) {
		status := "OK"
		if !ok {
			status = "FAIL"
			failures++
		}
		fmt.Printf("[%s] %s: %s\n", status, name, detail)
	}

	// 1. config file readable.
	f, cfgErr := config.Load()
	check("config readable", cfgErr == nil, fmt.Sprintf("%s (%v)", config.ConfigPath(), cfgErr))

	// 2. relay URL parseable.
	relayRaw := f.Get("TETHER_RELAY_URL")
	relayURL, urlErr := config.ParseRelayURL(relayRaw)
	check("relay URL", urlErr == nil, fmt.Sprintf("%q -> %s (%v)", relayRaw, relayURL, urlErr))

	// 3. daemon running or startable.
	c, ec := ensureClient(ctx)
	check("daemon", ec == ExitOK, fmt.Sprintf("endpoint %s", daemon.Endpoint()))
	if c != nil {
		defer c.Close()
	}

	// 4. local socket permissions.
	check("socket permissions", socketPermOK(), socketPermDetail())

	// 5/6. WSS reachability and RTT.
	if urlErr == nil {
		rtt, dialErr := dialRTT(ctx, relayURL)
		check("relay WSS", dialErr == nil, fmt.Sprintf("dial %s (%v)", relayURL, dialErr))
		check("relay RTT", dialErr == nil, fmt.Sprintf("%s", rtt.Round(time.Millisecond)))
	} else {
		check("relay WSS", false, "no valid relay URL")
		check("relay RTT", false, "no valid relay URL")
	}

	// 7. proxy environment.
	check("proxy env", true, proxySummary())

	// 8. session pool summary.
	if c != nil {
		var out struct {
			Sessions []daemon.SessionInfo `json:"sessions"`
		}
		callCtx, cancel := context.WithTimeout(ctx, daemon.RPCTimeout)
		defer cancel()
		if err := c.Call(callCtx, "ls", nil, &out); err != nil {
			check("session pool", false, err.Error())
		} else {
			invalid := 0
			for _, s := range out.Sessions {
				if s.Invalid {
					invalid++
				}
			}
			detail := fmt.Sprintf("%d session(s)", len(out.Sessions))
			if invalid > 0 {
				detail += fmt.Sprintf(", %d invalid (relay record gone — re-pair or disconnect)", invalid)
			}
			check("session pool", true, detail)
		}
	} else {
		check("session pool", false, "daemon unavailable")
	}

	// 9. binary sources (multi-session-desktop requirement 8.1): where
	// tether-control / tether-control-daemon / tether-agent resolve from.
	locs := resolveBinaries()
	binOK, binDetail := binarySourceSummary(locs)
	check("binary sources", binOK, binDetail)

	if failures > 0 {
		return 1
	}
	return ExitOK
}

func socketPermOK() bool {
	if runtime.GOOS == "windows" {
		return true // DACL is enforced at pipe creation.
	}
	fi, err := os.Stat(daemon.Endpoint())
	if err != nil {
		return false
	}
	if fi.Mode().Perm() != 0o600 {
		return false
	}
	di, err := os.Stat(filepath.Dir(daemon.Endpoint()))
	return err == nil && di.Mode().Perm() == 0o700
}

func socketPermDetail() string {
	if runtime.GOOS == "windows" {
		return "named pipe DACL restricted to current user"
	}
	fi, err := os.Stat(daemon.Endpoint())
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("socket %04o, dir %s", fi.Mode().Perm(), filepath.Dir(daemon.Endpoint()))
}

func dialRTT(ctx context.Context, url string) (time.Duration, error) {
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	start := time.Now()
	ws, _, err := websocket.Dial(dctx, url, &websocket.DialOptions{HTTPClient: hc})
	if err != nil {
		return 0, err
	}
	rtt := time.Since(start)
	ws.CloseNow()
	return rtt, nil
}

func proxySummary() string {
	s := ""
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY"} {
		if v := os.Getenv(k); v != "" {
			s += fmt.Sprintf("%s=%s ", k, v)
		}
	}
	if s == "" {
		return "no proxy variables set"
	}
	return s
}
