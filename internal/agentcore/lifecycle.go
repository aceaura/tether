package agentcore

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/transport"
)

// lifecycleLoop watches TTL, idle timeout and cancellation; it returns the
// exit reason string. A long-lived session (Options.Long) has neither a TTL
// nor an idle deadline: it only ends on cancellation, so the loop never
// reports ttl_expired / idle_timeout (multi-session-desktop requirement 3.4).
func (a *Agent) lifecycleLoop(ctx context.Context) string {
	if a.long {
		<-ctx.Done()
		return "interrupted"
	}
	ttlDeadline := a.started.Add(a.ttl)
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return "interrupted"
		case <-t.C:
			if time.Now().After(ttlDeadline) {
				return "ttl_expired"
			}
			if time.Now().After(time.Unix(0, a.idleUntil.Load())) {
				return "idle_timeout"
			}
		}
	}
}

func (a *Agent) touchIdle() {
	a.idleUntil.Store(time.Now().Add(a.idle).UnixNano())
}

// cleanup sends bye{reason}, removes runtime session files and keeps the
// audit log (requirement 2.4).
func (a *Agent) cleanup(reason string) {
	a.audit.Logf("BYE reason=%s", reason)
	data, _ := json.Marshal(map[string]string{"reason": reason})
	ctrl := proto.Ctrl{ID: proto.NewID(), TS: time.Now().Unix(), Type: "bye", Data: data}
	proto.SignCtrl(a.secret, &ctrl)
	if body, err := json.Marshal(ctrl); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.tr.Send(ctx, transport.Envelope{Kind: transport.KindCtrl, Body: body})
		cancel()
	}
	_ = a.tr.Close()
	_ = os.RemoveAll(config.SessionDir())
	a.audit.Logf("STOP")
	_ = a.audit.Close()
}
