package agentcore

import (
	"context"
	"encoding/json"
	"time"

	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/transport"
)

// heartbeatLoop sends a status heartbeat every HeartbeatInterval. This is
// independent of the wire-level keepalive ping (requirement 9.2).
func (a *Agent) heartbeatLoop(ctx context.Context) {
	t := time.NewTicker(a.hbEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.sendHeartbeat(ctx)
		}
	}
}

func (a *Agent) sendHeartbeat(ctx context.Context) {
	hb := proto.Heartbeat{
		ID:       "heartbeat",
		TS:       time.Now().Unix(),
		Identity: a.caps.User + "@" + a.caps.Hostname,
		Host:     a.caps.Hostname,
		UptimeS:  int64(time.Since(a.started).Seconds()),
		TTLLeftS: a.ttlLeftS(),
	}
	proto.SignHeartbeat(a.secret, &hb)
	body, err := json.Marshal(hb)
	if err != nil {
		a.audit.Logf("ERROR heartbeat marshal: %v", err)
		return
	}
	if err := a.tr.Send(ctx, transport.Envelope{Kind: transport.KindHB, Body: body}); err != nil {
		if ctx.Err() == nil {
			a.audit.Logf("ERROR heartbeat send: %v", err)
		}
	}
}
