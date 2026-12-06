package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// TestOutboxSKOrdering: lexicographic order of OUTBOX sort keys must equal
// (timestamp, seq) delivery order (design.md §8.2).
func TestOutboxSKOrdering(t *testing.T) {
	base := time.UnixMilli(1700000000000)
	a := OutboxSK("agent", base, "m1", 0)
	b := OutboxSK("agent", base, "m1", 1)
	c := OutboxSK("agent", base.Add(time.Millisecond), "m1", 0)
	if !(a < b && b < c) {
		t.Fatalf("sort keys out of order: %q %q %q", a, b, c)
	}
	if got := outboxRolePrefix("agent"); a[:len(got)] != got {
		t.Fatalf("key %q does not start with role prefix %q", a, got)
	}
	if PairPK("h") != "PAIR#h" || SessPK("s") != "SESS#s" || ConnPK("c") != "CONN#c" || RLPK("ip") != "RL#ip" {
		t.Fatal("key prefixes wrong")
	}
}

// TestConnLifecycle runs against DynamoDB Local (DDB_ENDPOINT); without it
// the test skips, mirroring the handler package convention.
func TestConnLifecycle(t *testing.T) {
	ep := os.Getenv("DDB_ENDPOINT")
	if ep == "" {
		t.Skip("DDB_ENDPOINT not set; skipping DynamoDB Local tests")
	}
	const table = "tether-store-test"
	db := dynamodb.NewFromConfig(aws.Config{Region: "us-east-1"}, func(o *dynamodb.Options) {
		o.BaseEndpoint = aws.String(ep)
		o.Credentials = credentials.NewStaticCredentialsProvider("local", "local", "")
	})
	ctx := context.Background()
	_, err := db.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:   aws.String(table),
		BillingMode: types.BillingModePayPerRequest,
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange},
		},
	})
	var inUse *types.ResourceInUseException
	if err != nil && !errors.As(err, &inUse) {
		t.Fatalf("create table: %v", err)
	}

	s := New(aws.Config{Region: "us-east-1"}, table)
	connID := "store-test-conn"
	if err := s.PutConn(ctx, connID, time.Hour); err != nil {
		t.Fatal(err)
	}
	ci, err := s.GetConn(ctx, connID)
	if err != nil || ci.State != ConnNew {
		t.Fatalf("get after put: %+v %v", ci, err)
	}
	if err := s.AuthConn(ctx, connID, "sid-1", "agent", s.now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	ci, err = s.GetConn(ctx, connID)
	if err != nil || ci.State != ConnAuthed || ci.Sid != "sid-1" || ci.Role != "agent" {
		t.Fatalf("get after auth: %+v %v", ci, err)
	}
	if err := s.DeleteConn(ctx, connID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetConn(ctx, connID); !errors.Is(err, ErrNoConn) {
		t.Fatalf("get after delete: want ErrNoConn, got %v", err)
	}
	// Expired records are rejected even while the item still exists:
	// the auth window is enforced in GetConn, not by DynamoDB TTL.
	if err := s.PutConn(ctx, connID, -time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetConn(ctx, connID); !errors.Is(err, ErrNoConn) {
		t.Fatalf("expired conn: want ErrNoConn, got %v", err)
	}
	_ = s.DeleteConn(ctx, connID)
}

// ---- long-session lease (requirement 4.2 / 4.3 / 4.6) ----

const sessionTestTable = "tether-store-test"

// newSessionStore returns a Store bound to DynamoDB Local (skipping without
// DDB_ENDPOINT) with the single-table schema created idempotently.
func newSessionStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	ep := os.Getenv("DDB_ENDPOINT")
	if ep == "" {
		t.Skip("DDB_ENDPOINT not set; skipping DynamoDB Local tests")
	}
	db := dynamodb.NewFromConfig(aws.Config{Region: "us-east-1"}, func(o *dynamodb.Options) {
		o.BaseEndpoint = aws.String(ep)
		o.Credentials = credentials.NewStaticCredentialsProvider("local", "local", "")
	})
	ctx := context.Background()
	_, err := db.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:   aws.String(sessionTestTable),
		BillingMode: types.BillingModePayPerRequest,
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange},
		},
	})
	var inUse *types.ResourceInUseException
	if err != nil && !errors.As(err, &inUse) {
		t.Fatalf("create table: %v", err)
	}
	return New(aws.Config{Region: "us-east-1"}, sessionTestTable), ctx
}

func newSidForTest(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("sid-%d", time.Now().UnixNano())
}

func seedSession(t *testing.T, s *Store, ctx context.Context, sid string, long bool, exp int64) {
	t.Helper()
	if err := s.CreateSession(ctx, SessionItem{
		Sid: sid, AgentConn: "conn-a", ClientConn: "conn-c",
		TkAgentHash: "old-agent", TkClientHash: "old-client",
		State: StateActive, TTLSec: 3600, Exp: exp, Long: long,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
}

// TestRenewSessionThrottled: the conditional write must only land once less
// than half the lease is left, so a busy long session can never write more
// often than once per LeaseSec/2 (requirement 4.6 asks for >= LeaseSec/4).
func TestRenewSessionThrottled(t *testing.T) {
	s, ctx := newSessionStore(t)
	base := time.Now()
	var offset time.Duration
	s.Now = func() time.Time { return base.Add(offset) }

	sid := newSidForTest(t)
	exp := base.Add(time.Duration(LeaseSec) * time.Second).Unix()
	seedSession(t, s, ctx, sid, true, exp)

	// Fresh lease: renewal must be throttled away (no write, exp unchanged).
	if err := s.RenewSession(ctx, sid, s.LeaseExpiry()); err != nil {
		t.Fatalf("renew on fresh lease: %v", err)
	}
	si, err := s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.Exp != exp {
		t.Fatalf("fresh lease was rewritten: exp = %d, want %d", si.Exp, exp)
	}

	// A quarter of the lease later it is still throttled (interval > LeaseSec/4).
	offset = time.Duration(LeaseSec/4) * time.Second
	if err := s.RenewSession(ctx, sid, s.LeaseExpiry()); err != nil {
		t.Fatalf("renew at lease/4: %v", err)
	}
	si, err = s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.Exp != exp {
		t.Fatalf("renewal fired at lease/4: exp = %d, want %d", si.Exp, exp)
	}

	// Past half the lease: less than LeaseSec/2 is left, so the write lands.
	offset = time.Duration(LeaseSec/2+60) * time.Second
	want := s.LeaseExpiry()
	if err := s.RenewSession(ctx, sid, want); err != nil {
		t.Fatalf("renew past lease/2: %v", err)
	}
	si, err = s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.Exp != want {
		t.Fatalf("exp = %d, want renewed %d", si.Exp, want)
	}
	if !si.Long {
		t.Fatal("long flag lost on renewal")
	}

	// Immediately afterwards it is throttled again.
	if err := s.RenewSession(ctx, sid, s.LeaseExpiry()); err != nil {
		t.Fatalf("renew right after: %v", err)
	}
	si, err = s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.Exp != want {
		t.Fatalf("back-to-back renewal was not throttled: exp = %d, want %d", si.Exp, want)
	}

	// A missing session is not an error (renewal is best effort).
	if err := s.RenewSession(ctx, "no-such-session", s.LeaseExpiry()); err != nil {
		t.Fatalf("renew on missing session: %v", err)
	}
}

// TestMarkDetachedPressesExpForLongSession: one end detached keeps the lease
// (the peer must still be able to resume); BOTH ends detached presses exp to
// now+DetachedGrace. Short-lived sessions are never touched.
func TestMarkDetachedPressesExpForLongSession(t *testing.T) {
	s, ctx := newSessionStore(t)
	base := time.Now()
	s.Now = func() time.Time { return base }
	exp := base.Add(time.Duration(LeaseSec) * time.Second).Unix()

	sid := newSidForTest(t)
	seedSession(t, s, ctx, sid, true, exp)

	if err := s.MarkDetached(ctx, sid, RoleAgent); err != nil {
		t.Fatalf("mark agent detached: %v", err)
	}
	si, err := s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.AgentConn != "" {
		t.Fatalf("agent_conn = %q, want empty", si.AgentConn)
	}
	if si.Exp != exp {
		t.Fatalf("one end detached must keep the lease: exp = %d, want %d", si.Exp, exp)
	}

	if err := s.MarkDetached(ctx, sid, RoleClient); err != nil {
		t.Fatalf("mark client detached: %v", err)
	}
	si, err = s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session after both detached: %v", err)
	}
	want := base.Add(DetachedGrace).Unix()
	if si.Exp != want {
		t.Fatalf("both detached exp = %d, want now+DetachedGrace = %d", si.Exp, want)
	}
	if si.Exp >= exp {
		t.Fatal("detached grace must be shorter than the lease")
	}

	// A short-lived session keeps its fixed exp.
	sid2 := newSidForTest(t)
	seedSession(t, s, ctx, sid2, false, exp)
	if err := s.MarkDetached(ctx, sid2, RoleAgent); err != nil {
		t.Fatalf("mark agent detached (short): %v", err)
	}
	if err := s.MarkDetached(ctx, sid2, RoleClient); err != nil {
		t.Fatalf("mark client detached (short): %v", err)
	}
	si2, err := s.GetSession(ctx, sid2)
	if err != nil {
		t.Fatalf("get short session: %v", err)
	}
	if si2.Exp != exp {
		t.Fatalf("short session exp = %d, want unchanged %d", si2.Exp, exp)
	}

	// Marking a gone session stays a no-op.
	if err := s.MarkDetached(ctx, "no-such-session", RoleAgent); err != nil {
		t.Fatalf("mark detached on gone session: %v", err)
	}
}

// TestRebindConnRenewsLongSession: a resume re-leases a long session (whose
// exp may have been pressed down by MarkDetached) and leaves short ones alone.
func TestRebindConnRenewsLongSession(t *testing.T) {
	s, ctx := newSessionStore(t)
	base := time.Now()
	s.Now = func() time.Time { return base }

	sid := newSidForTest(t)
	pressed := base.Add(DetachedGrace).Unix()
	seedSession(t, s, ctx, sid, true, pressed)

	if err := s.RebindConn(ctx, sid, RoleAgent, "conn-new", "old-agent", "new-agent"); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	si, err := s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.AgentConn != "conn-new" || si.TkAgentHash != "new-agent" {
		t.Fatalf("rebind did not apply: %+v", si)
	}
	want := base.Add(time.Duration(LeaseSec) * time.Second).Unix()
	if si.Exp != want {
		t.Fatalf("long session exp after resume = %d, want now+LeaseSec = %d", si.Exp, want)
	}

	// Short-lived session: exp must stay exactly as created.
	sid2 := newSidForTest(t)
	fixed := base.Add(3600*time.Second + SessionGrace).Unix()
	seedSession(t, s, ctx, sid2, false, fixed)
	if err := s.RebindConn(ctx, sid2, RoleClient, "conn-new2", "old-client", "new-client"); err != nil {
		t.Fatalf("rebind short: %v", err)
	}
	si2, err := s.GetSession(ctx, sid2)
	if err != nil {
		t.Fatalf("get short session: %v", err)
	}
	if si2.Exp != fixed {
		t.Fatalf("short session exp = %d, want unchanged %d", si2.Exp, fixed)
	}
}

// TestCreateSessionShortExpiryUnchanged pins the short-lived contract:
// exp = now + TTLSec + SessionGrace, and Long=false by default.
func TestCreateSessionShortExpiryUnchanged(t *testing.T) {
	s, ctx := newSessionStore(t)
	base := time.Now()
	s.Now = func() time.Time { return base }

	sid := newSidForTest(t)
	if err := s.CreateSession(ctx, SessionItem{
		Sid: sid, AgentConn: "a", ClientConn: "c",
		TkAgentHash: "h1", TkClientHash: "h2", State: StateActive, TTLSec: 3600,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	si, err := s.GetSession(ctx, sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	want := base.Unix() + 3600 + int64(SessionGrace.Seconds())
	if si.Exp != want {
		t.Fatalf("exp = %d, want %d (now + ttl + grace)", si.Exp, want)
	}
	if si.Long {
		t.Fatal("session must default to short-lived")
	}
}
