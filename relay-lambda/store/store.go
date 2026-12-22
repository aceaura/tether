// Package store is the DynamoDB single-table persistence layer for the
// tether Lambda WS relay (design.md §8.2 / §8.3).
//
// Hard rule: this package (and the whole relay) MUST NOT import
// internal/crypto or internal/transport. The relay only ever sees hashes,
// public keys and ciphertext; session keys never reach this code.
package store

import (
	"errors"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// Named constants from the relay.* rows of the contract table in
// requirements.md. Values are fixed; do not scatter literals.
const (
	ConnAuthWindow = 10 * time.Second // window to present pair/resume after $connect
	// ConnByeGrace keeps an authed CONN# record readable this long after
	// $disconnect. API Gateway can deliver the $disconnect event before a bye
	// frame the endpoint already sent; deleting the record first turned that
	// bye into err{unauthenticated} and left a short-lived session's agent
	// running until its TTL. GetConn enforces exp, so the record stops
	// resolving on its own (D-18).
	ConnByeGrace      = 15 * time.Second
	PairMaxAttempts   = 5                // failed claims allowed per pair_hash
	IPMaxPairAttempts = 100              // pair attempts per source IP per IPRateWindow
	IPRateWindow      = 10 * time.Minute // window for per-IP rate limiting
	OutboxTTL         = 15 * time.Minute // retention of stashed ciphertext chunks
	OutboxMaxItems    = 2048             // max stashed chunks per session
	SessionGrace      = 10 * time.Minute // session record outlives agent TTL by this
	HelloMaxPerIP     = 200              // hello/connect budget per IP per IPRateWindow

	// LeaseSec is the lease length of a long-lived session (hello.long).
	// Its record expires at now+LeaseSec and is renewed on activity, so a
	// long session never dies on a fixed 2h10m boundary.
	LeaseSec = 7200
	// DetachedGrace bounds how long a long-lived session record survives
	// once BOTH ends are detached; MarkDetached presses exp down to it.
	DetachedGrace = 30 * time.Minute
	// ConnectMaxPerIP is the $connect (dial) budget per IP per IPRateWindow.
	// It is deliberately separate from HelloMaxPerIP: a long session dials
	// again on every resume, and those dials must not eat the hello budget.
	ConnectMaxPerIP = 600

	// PairCodeTTL mirrors crypto.PairCodeTTL (5m). The relay cannot import
	// internal/crypto, so the value is mirrored here as a named constant.
	PairCodeTTL = 5 * time.Minute
	// MinPairTTL / MaxPairTTL bound an agent-requested pair-code validity
	// (hello.pttl), mirroring the self-hosted relay's clamps.
	MinPairTTL = time.Minute
	MaxPairTTL = 30 * time.Minute
)

// Session states (design.md §8.2).
const (
	StatePairing        = "pairing"
	StateActive         = "active"
	StateAgentDetached  = "agent_detached"
	StateClientDetached = "client_detached"
	StateClosed         = "closed"
)

// Connection states (design.md §3.2 / §8.2).
const (
	ConnNew     = "new"
	ConnPending = "pending"
	ConnAuthed  = "authed"
)

// Roles.
const (
	RoleAgent  = "agent"
	RoleClient = "client"
)

// Rate-limit dimensions (sk of RL# items).
const (
	RLKindPair  = "PAIR"
	RLKindHello = "HELLO"
	// RLKindConnect counts $connect dials only. Kept separate from
	// RLKindHello so a long session's resume dials never consume the hello
	// budget (requirement 4.5).
	RLKindConnect = "CONNECT"
)

// Sentinel errors returned by the store; the handler maps them to err frames.
var (
	ErrPairExists   = errors.New("store: pair slot already exists")
	ErrPairNotFound = errors.New("store: pair slot not found")
	ErrPairLocked   = errors.New("store: pair slot locked (too many attempts)")
	ErrNoSession    = errors.New("store: session not found")
	ErrBadTicket    = errors.New("store: ticket hash mismatch")
	ErrNoConn       = errors.New("store: connection not found or expired")
	ErrRateLimited  = errors.New("store: rate limited")
)

// Store wraps a DynamoDB client bound to one table.
type Store struct {
	db    *dynamodb.Client
	table string

	// Now is a clock hook (defaults to time.Now); tests use it to make
	// OUTBOX sort keys deterministic.
	Now func() time.Time

	// LeaseSec / DetachedGrace override the package defaults above when
	// non-zero; the handler wires LEASE_SEC / DETACHED_GRACE_SEC from the
	// environment. Zero keeps the compiled-in defaults.
	LeaseSec      int64
	DetachedGrace time.Duration

	// Log is an optional structured-log hook, wired by the handler to its
	// whitelist-guarded logJSON. The store only ever passes sid / role /
	// action / result / size — never frame content (requirement 8.10).
	Log func(fields map[string]any)
}

// New constructs the store. When DDB_ENDPOINT is set (DynamoDB Local), the
// client uses that BaseEndpoint with static credentials.
func New(cfg aws.Config, table string) *Store {
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	var opts []func(*dynamodb.Options)
	if ep := os.Getenv("DDB_ENDPOINT"); ep != "" {
		opts = append(opts, func(o *dynamodb.Options) {
			o.BaseEndpoint = aws.String(ep)
			o.Credentials = credentials.NewStaticCredentialsProvider("local", "local", "")
		})
	}
	return &Store{
		db:    dynamodb.NewFromConfig(cfg, opts...),
		table: table,
		Now:   time.Now,
	}
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// leaseSec is the effective long-session lease length in seconds.
func (s *Store) leaseSec() int64 {
	if s.LeaseSec > 0 {
		return s.LeaseSec
	}
	return int64(LeaseSec)
}

// detachedGrace is the effective both-ends-detached retention window.
func (s *Store) detachedGrace() time.Duration {
	if s.DetachedGrace > 0 {
		return s.DetachedGrace
	}
	return DetachedGrace
}

func (s *Store) logf(fields map[string]any) {
	if s.Log != nil {
		s.Log(fields)
	}
}
