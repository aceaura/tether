package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/tether/internal/wire"
	"github.com/coder/websocket"
)

// quotaRelay answers every hello with rate_limited and reports each attempt.
func quotaRelay(t *testing.T, hits chan<- struct{}) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		f, err := wire.Decode(b)
		if err != nil || f.T != wire.TypeHello {
			return
		}
		select {
		case hits <- struct{}{}:
		default:
		}
		reply, err := wire.Encode(wire.Frame{
			T: wire.TypeErr, V: wire.ProtocolVersion,
			Code: wire.CodeRateLimited, Msg: "quota",
		})
		if err != nil {
			return
		}
		_ = ws.Write(ctx, websocket.MessageText, reply)
		ws.CloseNow()
	}))
	t.Cleanup(srv.Close)
	return strings.Replace(srv.URL, "http://", "ws://", 1)
}

// A rate_limited hello must wait out the relay quota window in BOTH modes:
// retrying every 3s keeps the per-IP window anchored and burns the hello
// budget (requirements 1.8, 3.6).
func TestPairLoopWaitsOutQuotaInBothModes(t *testing.T) {
	for _, long := range []bool{false, true} {
		t.Run(fmt.Sprintf("long=%v", long), func(t *testing.T) {
			shrinkDelays(t)
			out := captureTerm(t)
			hits := make(chan struct{}, 8)
			url := quotaRelay(t, hits)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			errCh := make(chan error, 1)
			go func() {
				_, _, err := pairLoop(ctx, url, time.Hour, time.Minute, "host", long)
				errCh <- err
			}()

			// Two hellos prove the loop retried instead of exiting or stalling.
			for i := 1; i <= 2; i++ {
				select {
				case <-hits:
				case <-time.After(5 * time.Second):
					t.Fatalf("hello attempt %d never reached the relay", i)
				}
			}
			cancel()
			if err := <-errCh; !errors.Is(err, context.Canceled) {
				t.Fatalf("pairLoop err=%v, want context.Canceled", err)
			}

			text := out.String()
			if !strings.Contains(text, "relay quota/auth window") {
				t.Fatalf("quota reply did not take the quota branch:\n%s", text)
			}
			if strings.Contains(text, "relay unreachable") {
				t.Fatalf("quota reply fell through to the fast-retry branch:\n%s", text)
			}
		})
	}
}
