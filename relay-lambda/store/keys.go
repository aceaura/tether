package store

import (
	"fmt"
	"time"
)

// Key prefixes are centralized here so they are never misspelled elsewhere.
const (
	pairPrefix   = "PAIR#"
	sessPrefix   = "SESS#"
	connPrefix   = "CONN#"
	rlPrefix     = "RL#"
	outboxPrefix = "OUTBOX#"
	skMeta       = "META"
)

// PairPK returns the partition key of a pairing slot.
func PairPK(pairHash string) string { return pairPrefix + pairHash }

// SessPK returns the partition key of a session (and its outbox chunks).
func SessPK(sid string) string { return sessPrefix + sid }

// ConnPK returns the partition key of a connection record.
func ConnPK(connID string) string { return connPrefix + connID }

// RLPK returns the partition key of a per-IP rate-limit counter.
func RLPK(ip string) string { return rlPrefix + ip }

// OutboxSK builds the ordered sort key of a stashed chunk:
//
//	OUTBOX#<role>#<ts_ms:013d>#<mid>#<seq:06d>
//
// Zero-padded millisecond timestamp + mid + six-digit seq guarantees that
// lexicographic order equals delivery order (design.md §8.2), so a Query
// with ScanIndexForward=true drains in order.
func OutboxSK(role string, ts time.Time, mid string, seq int) string {
	return fmt.Sprintf("%s%s#%013d#%s#%06d", outboxPrefix, role, ts.UnixMilli(), mid, seq)
}

func outboxRolePrefix(role string) string { return outboxPrefix + role + "#" }
