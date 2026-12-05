package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/proto"
	"github.com/aceaura/tether/internal/transport"
	"github.com/aceaura/tether/internal/version"
)

// RPC error codes. These share the wire err Code table (design §3.1) plus the
// daemon-local codes queue_full/busy/no_session/ambiguous_target (design §9.3).
const (
	CodeNoSession       = "no_session"
	CodeAmbiguousTarget = "ambiguous_target"
	CodeBusy            = "busy"
	CodeQueueFull       = "queue_full"
	CodeHeld            = "held"
	CodeOffline         = "offline"
	CodeConfig          = "config"
	CodeInternal        = "internal"
)

// Request is one line-delimited JSON RPC request (design §9.3).
type Request struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is the matching reply.
type Response struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

// RPCError is a machine-readable error carried in Response.Error.
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Code + ": " + e.Message }

// maxRPCLine bounds a single request/response line. A level-3 screen_result
// carries up to base64(proto.ScreenHardMaxBytes) ≈ 5.33 MiB plus JSON
// overhead; the limit stays at the wire ciphertext budget (8 MiB), not the
// exec output budget.
const maxRPCLine = 8 << 20

// rpcErrorFor maps a Go error to an RPCError with the right code.
func rpcErrorFor(err error) *RPCError {
	var re *RPCError
	if errors.As(err, &re) {
		return re
	}
	code := CodeInternal
	switch {
	case errors.Is(err, ErrNoSession):
		code = CodeNoSession
	case errors.Is(err, ErrAmbiguousTarget):
		code = CodeAmbiguousTarget
	case errors.Is(err, ErrBusy):
		code = CodeBusy
	case errors.Is(err, ErrQueueFull):
		code = CodeQueueFull
	case errors.Is(err, transport.ErrClosed):
		code = CodeOffline
	}
	return &RPCError{Code: code, Message: err.Error()}
}

func okResponse(id int, v any) Response {
	b, err := json.Marshal(v)
	if err != nil {
		return Response{ID: id, OK: false, Error: rpcErrorFor(err)}
	}
	return Response{ID: id, OK: true, Result: b}
}

func errResponse(id int, err error) Response {
	return Response{ID: id, OK: false, Error: rpcErrorFor(err)}
}

// dispatch routes a method name to its handler and wraps errors uniformly
// (design §9.3). The methods are ping/connect/ls/info/status/exec/disconnect/
// shutdown plus hold/release (design §9.7).
func (d *Daemon) dispatch(ctx context.Context, r Request) Response {
	switch r.Method {
	case "ping":
		return okResponse(r.ID, map[string]string{"version": version.Version})

	case "connect":
		var p struct {
			Code  string `json:"code"`
			Name  string `json:"name"`
			Relay string `json:"relay"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		info, err := d.connect(ctx, p.Code, p.Name, p.Relay)
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, info)

	case "ls":
		return okResponse(r.ID, map[string]any{"sessions": d.pool.List()})

	case "info":
		var p struct {
			Target string `json:"target"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		s, err := d.pool.Resolve(p.Target)
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, s.Caps())

	case "status":
		var p struct {
			Target string `json:"target"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		s, err := d.pool.Resolve(p.Target)
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, s.statusReport())

	case "exec":
		var p execParams
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		s, err := d.pool.Resolve(p.Target)
		if err != nil {
			return errResponse(r.ID, err)
		}
		c := proto.Command{Cmd: p.Cmd, Shell: p.Shell, Cwd: p.Cwd, Client: p.Client, Timeout: p.Timeout}
		res, err := s.Exec(ctx, c, p.NoWait)
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, res)

	case "input":
		var p struct {
			Target  string          `json:"target"`
			Events  json.RawMessage `json:"events"`
			Client  string          `json:"client,omitempty"`
			Purpose string          `json:"purpose,omitempty"`
			Timeout int             `json:"timeout,omitempty"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		s, err := d.pool.Resolve(p.Target)
		if err != nil {
			return errResponse(r.ID, err)
		}
		var ev []proto.InputEvent
		if err := json.Unmarshal(p.Events, &ev); err != nil {
			return errResponse(r.ID, &RPCError{Code: CodeInternal, Message: "bad events: " + err.Error()})
		}
		res, err := s.Input(ctx, proto.Input{Events: ev, Client: p.Client, Purpose: p.Purpose, Timeout: p.Timeout})
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, res)

	case "screen":
		var p struct {
			Target  string `json:"target"`
			Monitor int    `json:"monitor"`
			Level   int    `json:"level,omitempty"`
			Client  string `json:"client,omitempty"`
			Timeout int    `json:"timeout,omitempty"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		s, err := d.pool.Resolve(p.Target)
		if err != nil {
			return errResponse(r.ID, err)
		}
		res, err := s.Screen(ctx, proto.Screen{Monitor: p.Monitor, Level: p.Level, Client: p.Client, Timeout: p.Timeout})
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, res)

	case "hold":
		var p struct {
			Target string `json:"target"`
			Client string `json:"client"`
			TTLSec int    `json:"ttl_sec,omitempty"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		if p.Client == "" {
			return errResponse(r.ID, &RPCError{Code: CodeInternal, Message: "hold requires a client id"})
		}
		s, err := d.pool.Resolve(p.Target)
		if err != nil {
			return errResponse(r.ID, err)
		}
		h, err := s.acquireHold(p.Client, time.Duration(p.TTLSec)*time.Second)
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, map[string]any{
			"token":      h.Token,
			"expires_at": h.Expires.UTC().Format(time.RFC3339),
		})

	case "release":
		var p struct {
			Target string `json:"target"`
			Token  string `json:"token,omitempty"`
			Client string `json:"client,omitempty"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		s, err := d.pool.Resolve(p.Target)
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, map[string]any{"released": s.releaseHold(p.Token, p.Client)})

	case "disconnect":
		var p struct {
			Target string `json:"target"`
			All    bool   `json:"all"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return errResponse(r.ID, err)
		}
		closed, err := d.disconnect(p.Target, p.All)
		if err != nil {
			return errResponse(r.ID, err)
		}
		return okResponse(r.ID, map[string]any{"closed": closed})

	case "shutdown":
		d.triggerShutdown()
		return okResponse(r.ID, map[string]any{})

	default:
		return errResponse(r.ID, &RPCError{Code: CodeInternal, Message: "unknown method: " + r.Method})
	}
}

// execParams mirrors the exec RPC params (design §9.3).
type execParams struct {
	Target  string `json:"target"`
	Cmd     string `json:"cmd"`
	Shell   string `json:"shell,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Timeout int    `json:"timeout,omitempty"`
	Client  string `json:"client,omitempty"`
	NoWait  bool   `json:"no_wait,omitempty"`
}

// Client is the CLI-side RPC client over a local socket/pipe connection.
type Client struct {
	conn net.Conn
	mu   sync.Mutex
	r    *bufio.Reader
	w    *bufio.Writer
	next int
}

// NewClient constructs an RPC client on an established local connection.
func NewClient(conn net.Conn) *Client {
	return &Client{conn: conn, r: bufio.NewReaderSize(conn, maxRPCLine), w: bufio.NewWriter(conn)}
}

// Close closes the underlying connection.
func (c *Client) Close() error { return c.conn.Close() }

// Call sends one RPC and deserializes the result into out. An RPCError is
// returned as a Go error so callers can inspect its Code.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	c.next++
	req := Request{ID: c.next, Method: method, Params: raw}
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(dl)
	} else {
		_ = c.conn.SetDeadline(time.Now().Add(RPCTimeout))
	}
	if _, err := c.w.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("daemon unreachable: %w", err)
	}
	if err := c.w.Flush(); err != nil {
		return fmt.Errorf("daemon unreachable: %w", err)
	}

	respLine, err := c.r.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("daemon unreachable: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(respLine, &resp); err != nil {
		return err
	}
	if !resp.OK {
		if resp.Error != nil {
			return resp.Error
		}
		return &RPCError{Code: CodeInternal, Message: "rpc failed"}
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}
