package wire

import (
	"encoding/base64"
	"fmt"
	"sync"
	"time"
)

// Reassembler collects data-frame chunks per MsgID until complete. Chunks are
// placed by Seq, so arrival order does not matter (requirement 3A.6).
type Reassembler struct {
	mu   sync.Mutex
	now  func() time.Time
	msgs map[string]*partial
}

type partial struct {
	chunks map[int][]byte
	last   int // seq of the Last frame, -1 until seen
	first  time.Time
}

// NewReassembler builds a reassembler with an injectable clock for timeout tests.
func NewReassembler(now func() time.Time) *Reassembler {
	if now == nil {
		now = time.Now
	}
	return &Reassembler{now: now, msgs: make(map[string]*partial)}
}

// Add ingests one data frame. When the message is complete it returns the
// full ciphertext and true; otherwise false. Duplicate seqs are idempotent.
func (r *Reassembler) Add(f Frame) ([]byte, bool, error) {
	if f.T != TypeData {
		return nil, false, fmt.Errorf("wire: reassemble: not a data frame: %q", f.T)
	}
	if f.MsgID == "" {
		return nil, false, fmt.Errorf("wire: reassemble: missing mid")
	}
	if f.Seq < 0 || f.Seq >= MaxChunksPerMsg {
		return nil, false, fmt.Errorf("wire: reassemble: seq %d out of range", f.Seq)
	}
	raw, err := base64.StdEncoding.DecodeString(f.Body)
	if err != nil {
		return nil, false, fmt.Errorf("wire: reassemble: body not base64: %w", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	p := r.msgs[f.MsgID]
	if p == nil {
		p = &partial{chunks: make(map[int][]byte), last: -1, first: r.now()}
		r.msgs[f.MsgID] = p
	}
	if _, dup := p.chunks[f.Seq]; dup {
		// Idempotent: a repeated seq never corrupts the result.
		return nil, false, nil
	}
	if len(p.chunks) >= MaxChunksPerMsg {
		delete(r.msgs, f.MsgID)
		return nil, false, fmt.Errorf("wire: reassemble: %s exceeds MaxChunksPerMsg %d", f.MsgID, MaxChunksPerMsg)
	}
	if p.last >= 0 && f.Seq > p.last {
		delete(r.msgs, f.MsgID)
		return nil, false, fmt.Errorf("wire: reassemble: %s seq %d past last %d", f.MsgID, f.Seq, p.last)
	}
	p.chunks[f.Seq] = raw
	if f.Last {
		if p.last >= 0 && p.last != f.Seq {
			delete(r.msgs, f.MsgID)
			return nil, false, fmt.Errorf("wire: reassemble: %s conflicting last markers", f.MsgID)
		}
		p.last = f.Seq
	}
	if p.last < 0 || len(p.chunks) != p.last+1 {
		return nil, false, nil
	}
	// All seqs are in [0, last] and distinct, so count == last+1 means complete.
	total := 0
	for _, c := range p.chunks {
		total += len(c)
	}
	out := make([]byte, 0, total)
	for i := 0; i <= p.last; i++ {
		out = append(out, p.chunks[i]...)
	}
	delete(r.msgs, f.MsgID)
	return out, true, nil
}

// Sweep drops partial messages older than ReassembleTimeout and returns their
// MsgIDs so the caller can reply err{reassembly_failed}.
func (r *Reassembler) Sweep() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var expired []string
	for mid, p := range r.msgs {
		if now.Sub(p.first) > ReassembleTimeout {
			delete(r.msgs, mid)
			expired = append(expired, mid)
		}
	}
	return expired
}

// Pending reports how many messages are currently being assembled.
func (r *Reassembler) Pending() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.msgs)
}
