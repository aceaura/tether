package main

// Task-18 OUTBOX boundary tests (design.md §8.2 溢出降级 / §8.3): overflow
// drop-oldest, partial-delivery retry, idempotent close cleanup. Same
// DynamoDB Local convention as handler_test.go: run with
// DDB_ENDPOINT=http://localhost:8000; without it the whole package skips.

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/aceaura/tether/internal/wire"
	relay "github.com/aceaura/tether/relay-lambda/store"
)

// failPoster wraps mockPoster with an injectable per-frame failure so a
// replay can fail on a chosen chunk (partial PostToConnection failure).
type failPoster struct {
	*mockPoster
	fail func(connID string, f wire.Frame) error
}

func (p *failPoster) Post(ctx context.Context, connID string, f wire.Frame) error {
	if p.fail != nil {
		if err := p.fail(connID, f); err != nil {
			return err
		}
	}
	return p.mockPoster.Post(ctx, connID, f)
}

// seedOutbox writes n OUTBOX items directly via BatchWriteItem (bypassing
// Enqueue's per-item count so filling the cap stays fast). Timestamps grow
// with i, so item m0000 is the oldest.
func seedOutbox(t *testing.T, sid, role string, n int, base time.Time) {
	t.Helper()
	db := localDB(ddbEndpoint(t))
	ctx := context.Background()
	var reqs []ddbtypes.WriteRequest
	for i := 0; i < n; i++ {
		f := dataFrame(sid, fmt.Sprintf("m%04d", i), 0, true, "seed")
		b, err := wire.Encode(f)
		if err != nil {
			t.Fatalf("encode seed frame: %v", err)
		}
		reqs = append(reqs, ddbtypes.WriteRequest{PutRequest: &ddbtypes.PutRequest{
			Item: map[string]ddbtypes.AttributeValue{
				"pk":    &ddbtypes.AttributeValueMemberS{Value: relay.SessPK(sid)},
				"sk":    &ddbtypes.AttributeValueMemberS{Value: relay.OutboxSK(role, base.Add(time.Duration(i)*time.Millisecond), f.MsgID, f.Seq)},
				"frame": &ddbtypes.AttributeValueMemberS{Value: string(b)},
				"exp":   &ddbtypes.AttributeValueMemberN{Value: fmt.Sprintf("%d", time.Now().Add(relay.OutboxTTL).Unix())},
			},
		}})
	}
	for len(reqs) > 0 {
		batch := reqs
		if len(batch) > 25 {
			batch = batch[:25]
		}
		reqs = reqs[len(batch):]
		for attempt := 0; len(batch) > 0; attempt++ {
			if attempt >= 5 {
				t.Fatalf("seed outbox: %d unprocessed after retries", len(batch))
			}
			out, err := db.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
				RequestItems: map[string][]ddbtypes.WriteRequest{testTable: batch},
			})
			if err != nil {
				t.Fatalf("seed outbox batch: %v", err)
			}
			batch = out.UnprocessedItems[testTable]
		}
	}
}

func createOutboxSession(t *testing.T, s *relay.Store, sid string) {
	t.Helper()
	if err := s.CreateSession(context.Background(), relay.SessionItem{
		Sid: sid, AgentConn: "a", ClientConn: "c",
		TkAgentHash: "h1", TkClientHash: "h2", State: relay.StateActive, TTLSec: 3600,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
}

// TestOutboxOverflowDropsOldest: at the OutboxMaxItems cap, Enqueue evicts
// the oldest chunk ACROSS roles, keeps the total bounded, logs the eviction
// and never errors the sender (design.md §8.2 溢出降级).
func TestOutboxOverflowDropsOldest(t *testing.T) {
	s, _, _ := newTestRouter(t)
	ctx := context.Background()
	var logs []map[string]any
	s.Log = func(fields map[string]any) { logs = append(logs, fields) }

	sid := rid() + rid()
	createOutboxSession(t, s, sid)
	// All seeded timestamps are in the past so the new frame sorts last.
	seedOutbox(t, sid, relay.RoleAgent, relay.OutboxMaxItems, time.Now().Add(-time.Hour))

	// Overflow on the OTHER role: the cap is per session, so the oldest
	// agent chunk (m0000) must be evicted for the client frame.
	fNew := dataFrame(sid, "new", 0, true, "fresh")
	if err := s.Enqueue(ctx, sid, relay.RoleClient, fNew); err != nil {
		t.Fatalf("enqueue at cap must degrade, not error: %v", err)
	}
	agents, _, err := s.Drain(ctx, sid, relay.RoleAgent)
	if err != nil {
		t.Fatalf("drain agent: %v", err)
	}
	clients, _, err := s.Drain(ctx, sid, relay.RoleClient)
	if err != nil {
		t.Fatalf("drain client: %v", err)
	}
	if len(agents)+len(clients) != relay.OutboxMaxItems {
		t.Fatalf("total = %d, want bounded at %d", len(agents)+len(clients), relay.OutboxMaxItems)
	}
	if len(clients) != 1 || clients[0].MsgID != "new" {
		t.Fatalf("new frame not stashed: %+v", clients)
	}
	if agents[0].MsgID != "m0001" || agents[len(agents)-1].MsgID != fmt.Sprintf("m%04d", relay.OutboxMaxItems-1) {
		t.Fatalf("oldest not evicted: first=%s last=%s", agents[0].MsgID, agents[len(agents)-1].MsgID)
	}

	// A second overflow keeps the bound and evicts the next-oldest.
	if err := s.Enqueue(ctx, sid, relay.RoleClient, dataFrame(sid, "new2", 0, true, "fresh2")); err != nil {
		t.Fatalf("second overflow enqueue: %v", err)
	}
	agents, _, _ = s.Drain(ctx, sid, relay.RoleAgent)
	clients, _, _ = s.Drain(ctx, sid, relay.RoleClient)
	if len(agents)+len(clients) != relay.OutboxMaxItems || agents[0].MsgID != "m0002" {
		t.Fatalf("second overflow wrong: total=%d first=%s", len(agents)+len(clients), agents[0].MsgID)
	}

	evicts := 0
	for _, l := range logs {
		if l["action"] == "outbox_evict" {
			evicts++
			if l["sid"] != sid || l["size"] != 1 {
				t.Fatalf("evict log wrong: %+v", l)
			}
			if _, leaked := l["frame"]; leaked {
				t.Fatal("evict log must never carry frame content")
			}
		}
	}
	if evicts != 2 {
		t.Fatalf("got %d outbox_evict logs, want 2", evicts)
	}
}

// TestResumePartialFailureRetries: when PostToConnection fails mid-replay,
// the delivered prefix is deleted exactly, the undelivered chunks stay in
// the OUTBOX, and a second resume redelivers ONLY those (no duplicates).
func TestResumePartialFailureRetries(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)
	fp := &failPoster{mockPoster: m}
	r.Posters = func(string, string) ConnectionPoster { return fp }

	mid := "m-" + rid()
	for seq := 0; seq < 3; seq++ {
		if err := s.Enqueue(ctx, fx.sid, relay.RoleAgent, dataFrame(fx.sid, mid, seq, seq == 2, fmt.Sprintf("chunk-%d", seq))); err != nil {
			t.Fatalf("enqueue seq %d: %v", seq, err)
		}
	}
	doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))

	// First resume: chunk 0 delivers, chunk 1 fails, chunk 2 never tried.
	fp.fail = func(_ string, f wire.Frame) error {
		if f.T == wire.TypeData && f.Seq == 1 {
			return errors.New("transient post failure")
		}
		return nil
	}
	conn1 := "c-" + rid()
	connect(t, r, conn1, fx.ip)
	sendFrame(t, r, conn1, fx.ip, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: fx.tkAgent})
	resumed1, ok := m.firstOfType(conn1, wire.TypeResumed)
	if !ok {
		t.Fatalf("no resumed frame (err=%q)", m.lastErrCode(conn1))
	}
	frames, _, err := s.Drain(ctx, fx.sid, relay.RoleAgent)
	if err != nil {
		t.Fatalf("drain after partial: %v", err)
	}
	if len(frames) != 2 || frames[0].Seq != 1 || frames[1].Seq != 2 {
		t.Fatalf("undelivered chunks not kept: %+v", frames)
	}

	// Retry with the fresh ticket: only chunks 1 and 2 are redelivered.
	fp.fail = nil
	conn2 := "c-" + rid()
	connect(t, r, conn2, fx.ip)
	sendFrame(t, r, conn2, fx.ip, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: resumed1.Ticket})
	if _, ok := m.firstOfType(conn2, wire.TypeResumed); !ok {
		t.Fatalf("retry resume failed (err=%q)", m.lastErrCode(conn2))
	}
	frames, _, err = s.Drain(ctx, fx.sid, relay.RoleAgent)
	if err != nil || len(frames) != 0 {
		t.Fatalf("outbox not cleared after retry: %d frames err=%v", len(frames), err)
	}
	dataOn := func(conn string) []wire.Frame {
		var out []wire.Frame
		for _, f := range m.framesFor(conn) {
			if f.T == wire.TypeData {
				out = append(out, f)
			}
		}
		return out
	}
	d1, d2 := dataOn(conn1), dataOn(conn2)
	if len(d1) != 1 || d1[0].Seq != 0 {
		t.Fatalf("first resume delivered wrong chunks: %+v", d1)
	}
	if len(d2) != 2 || d2[0].Seq != 1 || d2[1].Seq != 2 {
		t.Fatalf("retry must redeliver ONLY chunks 1,2: %+v", d2)
	}
}

// TestCloseCleanupIdempotent: repeated bye / $disconnect / CloseSession
// never error and never touch another session's items.
func TestCloseCleanupIdempotent(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)
	fx2 := setupPair(t, m, r) // bystander session that must stay intact
	for _, role := range []string{relay.RoleAgent, relay.RoleClient} {
		if err := s.Enqueue(ctx, fx.sid, role, dataFrame(fx.sid, "m-"+rid(), 0, true, "stashed")); err != nil {
			t.Fatalf("enqueue %s: %v", role, err)
		}
	}
	if err := s.Enqueue(ctx, fx2.sid, relay.RoleClient, dataFrame(fx2.sid, "m-"+rid(), 0, true, "bystander")); err != nil {
		t.Fatalf("enqueue bystander: %v", err)
	}

	sendFrame(t, r, fx.agentConn, fx.ip, wire.Frame{T: wire.TypeBye, Msg: "done"})
	if _, err := s.GetSession(ctx, fx.sid); !errors.Is(err, relay.ErrNoSession) {
		t.Fatalf("session not closed: %v", err)
	}
	// Repeated bye on the same (still authed) connection: no error frame.
	sendFrame(t, r, fx.agentConn, fx.ip, wire.Frame{T: wire.TypeBye, Msg: "done again"})
	if code := m.lastErrCode(fx.agentConn); code != "" {
		t.Fatalf("repeated bye errored: %q", code)
	}
	// Repeated $disconnect on both ends: no error frames.
	for i := 0; i < 2; i++ {
		doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))
		doHandle(t, r, wsEvent("$disconnect", fx.clientConn, fx.ip, ""))
	}
	for _, conn := range []string{fx.agentConn, fx.clientConn} {
		if code := m.lastErrCode(conn); code != "" {
			t.Fatalf("repeated disconnect on %s errored: %q", conn, code)
		}
	}
	// Direct store-level repetition: CloseSession and MarkDetached on the
	// already-gone session are no-ops, not errors.
	for i := 0; i < 2; i++ {
		if err := s.CloseSession(ctx, fx.sid); err != nil {
			t.Fatalf("repeated CloseSession: %v", err)
		}
		if err := s.MarkDetached(ctx, fx.sid, relay.RoleAgent); err != nil {
			t.Fatalf("MarkDetached on gone session: %v", err)
		}
	}
	// Nothing of the bystander session was deleted.
	if _, err := s.GetSession(ctx, fx2.sid); err != nil {
		t.Fatalf("bystander session damaged: %v", err)
	}
	frames, _, err := s.Drain(ctx, fx2.sid, relay.RoleClient)
	if err != nil || len(frames) != 1 {
		t.Fatalf("bystander outbox damaged: %d frames err=%v", len(frames), err)
	}
}
