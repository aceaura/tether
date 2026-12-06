package main

import (
	"context"
	"errors"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"github.com/aceaura/tether/internal/wire"
	relay "github.com/aceaura/tether/relay-lambda/store"
)

// Caller is the per-invocation context extracted from the API Gateway event
// (design.md §8.4).
type Caller struct {
	ConnID   string
	SourceIP string
	Domain   string
	Stage    string
	Poster   ConnectionPoster
}

// Router routes $connect / $disconnect / $default to the handlers.
type Router struct {
	Store *relay.Store
	// SessionTTLSec is the SHORT-lived session lifetime (SESSION_TTL_SEC):
	// exp = now + SessionTTLSec + SessionGrace. Long sessions ignore it.
	SessionTTLSec int64
	// LeaseSec / DetachedGraceSec / ConnectMaxPerIP override the compiled-in
	// relay-lambda defaults (LEASE_SEC / DETACHED_GRACE_SEC /
	// CONNECT_MAX_PER_IP). Zero keeps the defaults.
	LeaseSec         int64
	DetachedGraceSec int64
	ConnectMaxPerIP  int
	// Posters builds the delivery client for an event's domain/stage; tests
	// inject a mock factory.
	Posters func(domain, stage string) ConnectionPoster
}

// leaseSec is the effective long-session lease length in seconds.
func (r *Router) leaseSec() int64 {
	if r.LeaseSec > 0 {
		return r.LeaseSec
	}
	return int64(relay.LeaseSec)
}

// connectMaxPerIP is the effective $connect budget per IP per window.
func (r *Router) connectMaxPerIP() int {
	if r.ConnectMaxPerIP > 0 {
		return r.ConnectMaxPerIP
	}
	return relay.ConnectMaxPerIP
}

// frameError is an error that maps to a specific err-frame code. Anything
// else becomes err{internal}.
type frameError struct {
	code string
	msg  string
}

func (e *frameError) Error() string { return e.code + ": " + e.msg }

func errf(code, msg string) error { return &frameError{code: code, msg: msg} }

// Handle is the Lambda entry point. It NEVER returns an error to Lambda:
// every failure is delivered as a 200 + err frame, because a Lambda error
// would make API Gateway drop the WebSocket connection (task 9.2).
func (r *Router) Handle(ctx context.Context, ev events.APIGatewayWebsocketProxyRequest) (events.APIGatewayProxyResponse, error) {
	start := time.Now()
	c := Caller{
		ConnID:   ev.RequestContext.ConnectionID,
		SourceIP: ev.RequestContext.Identity.SourceIP,
		Domain:   ev.RequestContext.DomainName,
		Stage:    ev.RequestContext.Stage,
	}
	if r.Posters != nil {
		c.Poster = r.Posters(c.Domain, c.Stage)
	}
	route := ev.RequestContext.RouteKey

	var err error
	switch route {
	case "$connect":
		err = handleConnect(ctx, r, c)
	case "$disconnect":
		err = handleDisconnect(ctx, r, c)
	case "$default":
		err = handleDefault(ctx, r, c, ev)
	default:
		// Unknown route keys are ignored; frames never carry "action", so
		// everything real lands on $default (design.md §8.1).
	}

	result, code := "ok", ""
	if err != nil {
		fe := &frameError{}
		if !errors.As(err, &fe) {
			fe = &frameError{code: wire.CodeInternal, msg: "internal relay error"}
		}
		result, code = "error", fe.code
		// $connect must not deliver anything to the connection — it is not
		// ready yet (design.md §8.1).
		if route != "$connect" && c.Poster != nil {
			if perr := c.Poster.PostErr(ctx, c.ConnID, fe.code, fe.msg); perr != nil {
				logJSON(map[string]any{"route": route, "conn": c.ConnID, "action": "post_err", "result": "error", "code": fe.code})
			}
		}
	}
	logJSON(map[string]any{
		"route":      route,
		"conn":       c.ConnID,
		"action":     route,
		"result":     result,
		"code":       code,
		"latency_ms": time.Since(start).Milliseconds(),
	})
	return events.APIGatewayProxyResponse{StatusCode: 200}, nil
}
