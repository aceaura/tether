// Package proto defines the signed inner messages exchanged between the
// tether client and agent: Command, Result, Heartbeat and Ctrl.
//
// The HMAC layer is not a second encryption layer: confidentiality comes from
// the AEAD session (internal/crypto). HMAC is kept because it carries the
// MaxClockSkew freshness check, it has mature tests ported from qcs-bridge,
// and the sqs compatibility backend has no AEAD and needs it. The HMAC secret
// is never pre-shared; it is derived from the session key (DeriveHMACSecret).
package proto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxOutputBytes caps stdout+stderr carried in a single result message,
	// sized for "what an LLM can read", decoupled from transport limits.
	MaxOutputBytes = 65536
	// MaxClockSkew is the accepted bidirectional age of a signed command.
	MaxClockSkew = 5 * time.Minute
	// MaxCmdTimeout is the upper bound of a single command timeout, in seconds.
	MaxCmdTimeout = 300
	// DefaultCmdTimeout is the command timeout when unspecified, in seconds.
	DefaultCmdTimeout = 120
)

type Command struct {
	ID      string `json:"id"`
	TS      int64  `json:"ts"`
	Cmd     string `json:"cmd"`
	Shell   string `json:"shell,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Client  string `json:"client,omitempty"` // 发起方 harness 标识（需求 11B.4）
	Timeout int    `json:"timeout_sec"`
	Sig     string `json:"sig"`
}

type Result struct {
	ID         string `json:"id"`
	TS         int64  `json:"ts"`
	ExitCode   int    `json:"exit_code"`
	Shell      string `json:"shell,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Truncated  bool   `json:"truncated"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Rejected   string `json:"rejected,omitempty"`
	FullOutput string `json:"full_output,omitempty"`
	Sig        string `json:"sig"`
}

type Heartbeat struct {
	ID       string `json:"id"` // 恒为 "heartbeat"
	TS       int64  `json:"ts"`
	Identity string `json:"identity"`
	Host     string `json:"host"`
	UptimeS  int64  `json:"uptime_sec"`
	TTLLeftS int64  `json:"ttl_left_sec"`
	Sig      string `json:"sig"`
}

type Ctrl struct {
	ID   string          `json:"id"`
	TS   int64           `json:"ts"`
	Type string          `json:"type"` // caps_request | caps | bye
	Data json.RawMessage `json:"data,omitempty"`
	Sig  string          `json:"sig"`
}

// NewID returns 16 random bytes hex-encoded as a message id.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Sign returns hex(HMAC-SHA256(secret, payload)).
func Sign(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func commandPayload(c Command) string {
	return strings.Join([]string{c.ID, strconv.FormatInt(c.TS, 10), c.Cmd, c.Shell, c.Cwd, c.Client, strconv.Itoa(c.Timeout)}, "|")
}

func resultPayload(r Result) string {
	return strings.Join([]string{r.ID, strconv.FormatInt(r.TS, 10), strconv.Itoa(r.ExitCode), r.Shell, strconv.FormatInt(r.DurationMs, 10), r.Stdout, r.Stderr, r.Rejected}, "|")
}

func heartbeatPayload(h Heartbeat) string {
	return strings.Join([]string{h.ID, strconv.FormatInt(h.TS, 10), h.Identity, h.Host, strconv.FormatInt(h.TTLLeftS, 10)}, "|")
}

func ctrlPayload(c Ctrl) string {
	return strings.Join([]string{c.ID, strconv.FormatInt(c.TS, 10), c.Type, string(c.Data)}, "|")
}

// checkSig compares signatures in constant time.
func checkSig(secret, payload, sig string) bool {
	return hmac.Equal([]byte(Sign(secret, payload)), []byte(sig))
}

func SignCommand(secret string, c *Command) { c.Sig = Sign(secret, commandPayload(*c)) }

// VerifyCommand checks signature and freshness; skew beyond MaxClockSkew in
// either direction is rejected.
func VerifyCommand(secret string, c Command) error {
	if !checkSig(secret, commandPayload(c), c.Sig) {
		return fmt.Errorf("bad signature")
	}
	if skew := time.Since(time.Unix(c.TS, 0)); skew > MaxClockSkew || skew < -MaxClockSkew {
		return fmt.Errorf("stale timestamp (%s off)", skew.Round(time.Second))
	}
	return nil
}

func SignResult(secret string, r *Result) { r.Sig = Sign(secret, resultPayload(*r)) }

func VerifyResult(secret string, r Result) bool { return checkSig(secret, resultPayload(r), r.Sig) }

func SignHeartbeat(secret string, h *Heartbeat) { h.Sig = Sign(secret, heartbeatPayload(*h)) }

func VerifyHeartbeat(secret string, h Heartbeat) bool {
	return checkSig(secret, heartbeatPayload(h), h.Sig)
}

func SignCtrl(secret string, c *Ctrl) { c.Sig = Sign(secret, ctrlPayload(*c)) }

func VerifyCtrl(secret string, c Ctrl) error {
	if !checkSig(secret, ctrlPayload(c), c.Sig) {
		return fmt.Errorf("bad signature")
	}
	return nil
}
