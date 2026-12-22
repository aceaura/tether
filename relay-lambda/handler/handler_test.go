package main

// Tests for the relay handler per design.md §8.8 (task 9). Storage is
// DynamoDB Local: run with DDB_ENDPOINT=http://localhost:8000 (docker run
// -d -p 8000:8000 amazon/dynamodb-local). Without DDB_ENDPOINT the whole
// package skips.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go/middleware"

	"github.com/aceaura/tether/internal/wire"
	relay "github.com/aceaura/tether/relay-lambda/store"
)

const testTable = "tether-relay-test"

var (
	tableOnce sync.Once
	tableErr  error
)

func ddbEndpoint(t *testing.T) string {
	t.Helper()
	ep := os.Getenv("DDB_ENDPOINT")
	if ep == "" {
		t.Skip("DDB_ENDPOINT not set; skipping DynamoDB Local tests (docker run -d -p 8000:8000 amazon/dynamodb-local)")
	}
	return ep
}

func localConfig(ep string) aws.Config {
	return aws.Config{
		Region:      "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("local", "local", ""),
	}
}

func localDB(ep string) *dynamodb.Client {
	return dynamodb.NewFromConfig(localConfig(ep), func(o *dynamodb.Options) {
		o.BaseEndpoint = aws.String(ep)
	})
}

// ensureTable creates the single table (pk/sk + TTL exp) once per run.
func ensureTable(t *testing.T, ep string) {
	t.Helper()
	tableOnce.Do(func() {
		db := localDB(ep)
		ctx := context.Background()
		_, err := db.CreateTable(ctx, &dynamodb.CreateTableInput{
			TableName:   aws.String(testTable),
			BillingMode: ddbtypes.BillingModePayPerRequest,
			AttributeDefinitions: []ddbtypes.AttributeDefinition{
				{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
				{AttributeName: aws.String("sk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			},
			KeySchema: []ddbtypes.KeySchemaElement{
				{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash},
				{AttributeName: aws.String("sk"), KeyType: ddbtypes.KeyTypeRange},
			},
		})
		var inUse *ddbtypes.ResourceInUseException
		if err != nil && !errors.As(err, &inUse) {
			tableErr = fmt.Errorf("create table: %w", err)
			return
		}
		if err == nil {
			w := dynamodb.NewTableExistsWaiter(db)
			if werr := w.Wait(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(testTable)}, 30*time.Second); werr != nil {
				tableErr = fmt.Errorf("wait table: %w", werr)
				return
			}
		}
		d, derr := db.DescribeTimeToLive(ctx, &dynamodb.DescribeTimeToLiveInput{TableName: aws.String(testTable)})
		if derr != nil {
			tableErr = fmt.Errorf("describe ttl: %w", derr)
			return
		}
		if d.TimeToLiveDescription == nil || d.TimeToLiveDescription.TimeToLiveStatus == ddbtypes.TimeToLiveStatusDisabled {
			if _, terr := db.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
				TableName: aws.String(testTable),
				TimeToLiveSpecification: &ddbtypes.TimeToLiveSpecification{
					AttributeName: aws.String("exp"),
					Enabled:       aws.Bool(true),
				},
			}); terr != nil {
				tableErr = fmt.Errorf("enable ttl: %w", terr)
			}
		}
	})
	if tableErr != nil {
		t.Fatalf("ensure table: %v", tableErr)
	}
}

// ---- mocks & helpers ----

type postedFrame struct {
	ConnID string
	Frame  wire.Frame
}

// mockPoster records deliveries and can simulate GoneException per conn.
type mockPoster struct {
	mu     sync.Mutex
	posts  []postedFrame
	closed []string
	gone   map[string]bool
}

func (m *mockPoster) Post(_ context.Context, connID string, f wire.Frame) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gone[connID] {
		return &types.GoneException{Message: aws.String("connection gone")}
	}
	m.posts = append(m.posts, postedFrame{ConnID: connID, Frame: f})
	return nil
}

func (m *mockPoster) PostErr(ctx context.Context, connID, code, msg string) error {
	return m.Post(ctx, connID, wire.Frame{T: wire.TypeErr, Code: code, Msg: msg})
}

func (m *mockPoster) Close(_ context.Context, connID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = append(m.closed, connID)
	return nil
}

func (m *mockPoster) setGone(connID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gone[connID] = true
}

func (m *mockPoster) framesFor(connID string) []wire.Frame {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []wire.Frame
	for _, p := range m.posts {
		if p.ConnID == connID {
			out = append(out, p.Frame)
		}
	}
	return out
}

func (m *mockPoster) firstOfType(connID string, t wire.Type) (wire.Frame, bool) {
	for _, f := range m.framesFor(connID) {
		if f.T == t {
			return f, true
		}
	}
	return wire.Frame{}, false
}

func (m *mockPoster) lastErrCode(connID string) string {
	code := ""
	for _, f := range m.framesFor(connID) {
		if f.T == wire.TypeErr {
			code = f.Code
		}
	}
	return code
}

func (m *mockPoster) wasClosed(connID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.closed {
		if c == connID {
			return true
		}
	}
	return false
}

func newTestRouter(t *testing.T) (*relay.Store, *mockPoster, *Router) {
	t.Helper()
	ep := ddbEndpoint(t)
	ensureTable(t, ep)
	s := relay.New(aws.Config{Region: "us-east-1"}, testTable)
	m := &mockPoster{gone: map[string]bool{}}
	r := &Router{
		Store:         s,
		SessionTTLSec: 3600,
		Posters:       func(string, string) ConnectionPoster { return m },
	}
	return s, m, r
}

func rid() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func randIP() string {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return fmt.Sprintf("10.%d.%d.%d", b[0], b[1], b[2])
}

func pubKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func wsEvent(route, connID, ip, body string) events.APIGatewayWebsocketProxyRequest {
	return events.APIGatewayWebsocketProxyRequest{
		RequestContext: events.APIGatewayWebsocketProxyRequestContext{
			RouteKey:     route,
			ConnectionID: connID,
			DomainName:   "example.execute-api.us-east-1.amazonaws.com",
			Stage:        "prod",
			Identity:     events.APIGatewayRequestIdentity{SourceIP: ip},
		},
		Body: body,
	}
}

func mustFrame(t *testing.T, f wire.Frame) string {
	t.Helper()
	b, err := wire.Encode(f)
	if err != nil {
		t.Fatalf("encode frame: %v", err)
	}
	return string(b)
}

func doHandle(t *testing.T, r *Router, ev events.APIGatewayWebsocketProxyRequest) {
	t.Helper()
	resp, err := r.Handle(context.Background(), ev)
	if err != nil {
		t.Fatalf("Handle returned error (must never): %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func connect(t *testing.T, r *Router, connID, ip string) {
	t.Helper()
	doHandle(t, r, wsEvent("$connect", connID, ip, ""))
}

func sendFrame(t *testing.T, r *Router, connID, ip string, f wire.Frame) {
	t.Helper()
	doHandle(t, r, wsEvent("$default", connID, ip, mustFrame(t, f)))
}

type pairFixture struct {
	ip         string
	ph         string
	agentConn  string
	clientConn string
	hsMsg1     string // base64 blob standing in for the agent's Noise msg1
	sid        string
	tkAgent    string
	tkClient   string
}

// setupPair runs the v2 hello/hs/pair sequence (design.md §4.5): hello_ok
// carries the sid, the pending agent stashes hs{seq:1} into the slot, and the
// client's paired carries pek = that msg1. The session is short-lived.
func setupPair(t *testing.T, m *mockPoster, r *Router) pairFixture {
	t.Helper()
	return setupPairMode(t, m, r, false)
}

// setupPairMode is setupPair with hello.long selectable.
func setupPairMode(t *testing.T, m *mockPoster, r *Router, long bool) pairFixture {
	t.Helper()
	fx := pairFixture{
		ip: randIP(), ph: rid() + rid(),
		agentConn: "c-" + rid(), clientConn: "c-" + rid(),
		hsMsg1: pubKey(),
	}
	connect(t, r, fx.agentConn, fx.ip)
	sendFrame(t, r, fx.agentConn, fx.ip, wire.Frame{
		T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: fx.ph, TTLSec: 3600, Long: long,
	})
	hok, ok := m.firstOfType(fx.agentConn, wire.TypeHelloOK)
	if !ok || hok.Sid == "" {
		t.Fatalf("hello_ok must carry a sid (err=%q)", m.lastErrCode(fx.agentConn))
	}
	sendFrame(t, r, fx.agentConn, fx.ip, wire.Frame{
		T: wire.TypeHS, Sid: hok.Sid, Seq: wire.HSMsg1, Body: fx.hsMsg1,
	})
	connect(t, r, fx.clientConn, fx.ip)
	sendFrame(t, r, fx.clientConn, fx.ip, wire.Frame{
		T: wire.TypePair, V: wire.ProtocolVersion, PairHash: fx.ph,
	})
	af, ok := m.firstOfType(fx.agentConn, wire.TypePaired)
	if !ok {
		t.Fatalf("agent got no paired frame (err=%q)", m.lastErrCode(fx.agentConn))
	}
	cf, ok := m.firstOfType(fx.clientConn, wire.TypePaired)
	if !ok {
		t.Fatalf("client got no paired frame (err=%q)", m.lastErrCode(fx.clientConn))
	}
	if af.Sid != hok.Sid {
		t.Fatalf("paired sid %q != hello_ok sid %q (sid must be created at hello)", af.Sid, hok.Sid)
	}
	fx.sid, fx.tkAgent, fx.tkClient = af.Sid, af.Ticket, cf.Ticket
	return fx
}

func rawPairItem(t *testing.T, ph string) map[string]ddbtypes.AttributeValue {
	t.Helper()
	db := localDB(ddbEndpoint(t))
	out, err := db.GetItem(context.Background(), &dynamodb.GetItemInput{
		TableName: aws.String(testTable),
		Key: map[string]ddbtypes.AttributeValue{
			"pk": &ddbtypes.AttributeValueMemberS{Value: relay.PairPK(ph)},
			"sk": &ddbtypes.AttributeValueMemberS{Value: "META"},
		},
	})
	if err != nil {
		t.Fatalf("raw get pair: %v", err)
	}
	return out.Item
}

func dataFrame(sid, mid string, seq int, last bool, payload string) wire.Frame {
	return wire.Frame{
		T: wire.TypeData, Sid: sid, MsgID: mid, Seq: seq, Last: last,
		Body: base64.StdEncoding.EncodeToString([]byte(payload)),
	}
}

// ---- 16 test cases (design.md §8.8) ----

func TestConnectCreatesPendingConn(t *testing.T) {
	s, m, r := newTestRouter(t)
	conn := "c-" + rid()
	before := time.Now().Unix()
	connect(t, r, conn, randIP())
	ci, err := s.GetConn(context.Background(), conn)
	if err != nil {
		t.Fatalf("GetConn: %v", err)
	}
	if ci.State != relay.ConnNew {
		t.Fatalf("state = %q, want new", ci.State)
	}
	if ci.Exp < before+8 || ci.Exp > time.Now().Unix()+11 {
		t.Fatalf("exp = %d, want ≈ now+10s", ci.Exp)
	}
	if len(m.framesFor(conn)) != 0 {
		t.Fatalf("$connect delivered %d frames; must deliver none", len(m.framesFor(conn)))
	}
}

func TestHelloCreatesPair(t *testing.T) {
	s, m, r := newTestRouter(t)
	ip, conn, ph := randIP(), "c-"+rid(), rid()+rid()
	connect(t, r, conn, ip)
	sendFrame(t, r, conn, ip, wire.Frame{
		T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: pubKey(), TTLSec: 3600,
	})
	ok, found := m.firstOfType(conn, wire.TypeHelloOK)
	if !found {
		t.Fatalf("no hello_ok (err=%q)", m.lastErrCode(conn))
	}
	if ok.ExpireAt <= time.Now().Unix() {
		t.Fatalf("hello_ok exp %d not in the future", ok.ExpireAt)
	}
	if ok.Sid == "" {
		t.Fatal("hello_ok must carry the sid since v2 (Noise prologue input)")
	}
	item := rawPairItem(t, ph)
	if item == nil {
		t.Fatal("PAIR# slot missing after hello")
	}
	if got := item["sid"].(*ddbtypes.AttributeValueMemberS).Value; got != ok.Sid {
		t.Fatalf("slot sid = %q, want hello_ok sid %q", got, ok.Sid)
	}
	ci, err := s.GetConn(context.Background(), conn)
	if err != nil || ci.State != relay.ConnPending {
		t.Fatalf("conn state = %q err=%v, want pending", ci.State, err)
	}
}

func TestHelloCollision(t *testing.T) {
	_, m, r := newTestRouter(t)
	ip, ph := randIP(), rid()+rid()
	conn1, conn2 := "c-"+rid(), "c-"+rid()
	connect(t, r, conn1, ip)
	sendFrame(t, r, conn1, ip, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: pubKey(), TTLSec: 3600})
	connect(t, r, conn2, ip)
	sendFrame(t, r, conn2, ip, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: pubKey(), TTLSec: 3600})
	if code := m.lastErrCode(conn2); code != wire.CodePairCollision {
		t.Fatalf("second hello err = %q, want pair_collision", code)
	}
	item := rawPairItem(t, ph)
	if item == nil {
		t.Fatal("slot vanished")
	}
	if got := item["agent_conn"].(*ddbtypes.AttributeValueMemberS).Value; got != conn1 {
		t.Fatalf("slot overwritten: agent_conn = %q, want %q", got, conn1)
	}
}

func TestPairMatchesAndDeletesSlot(t *testing.T) {
	s, m, r := newTestRouter(t)
	fx := setupPair(t, m, r)
	if _, err := s.GetSession(context.Background(), fx.sid); err != nil {
		t.Fatalf("SESS# not created: %v", err)
	}
	if rawPairItem(t, fx.ph) != nil {
		t.Fatal("PAIR# slot not deleted after successful pair")
	}
	af, _ := m.firstOfType(fx.agentConn, wire.TypePaired)
	cf, _ := m.firstOfType(fx.clientConn, wire.TypePaired)
	// v2 (§4.5): only the client's paired carries pek = the stashed Noise msg1.
	if af.Role != relay.RoleAgent || af.PeerKey != "" || af.Ticket == "" {
		t.Fatalf("agent paired frame wrong: %+v", af)
	}
	if cf.Role != relay.RoleClient || cf.PeerKey != fx.hsMsg1 || cf.Ticket == "" {
		t.Fatalf("client paired frame wrong: %+v", cf)
	}
	if af.Ticket == cf.Ticket {
		t.Fatal("both sides got the same ticket")
	}
	for _, conn := range []string{fx.agentConn, fx.clientConn} {
		ci, err := s.GetConn(context.Background(), conn)
		if err != nil || ci.State != relay.ConnAuthed || ci.Sid != fx.sid {
			t.Fatalf("conn %s: state=%q sid=%q err=%v, want authed/%s", conn, ci.State, ci.Sid, err, fx.sid)
		}
	}
}

// v2 (§4.5): authed hs is forwarded verbatim; with the peer gone it is
// dropped and never stashed in the OUTBOX (resume never re-runs the handshake).
func TestHSForwardedAndNeverOutboxed(t *testing.T) {
	s, m, r := newTestRouter(t)
	fx := setupPair(t, m, r)
	f := wire.Frame{T: wire.TypeHS, Sid: fx.sid, Seq: wire.HSMsg2, Body: pubKey()}
	sendFrame(t, r, fx.clientConn, fx.ip, f)
	got, found := m.firstOfType(fx.agentConn, wire.TypeHS)
	if !found {
		t.Fatalf("hs not forwarded to agent (err=%q)", m.lastErrCode(fx.clientConn))
	}
	wantBytes, _ := wire.Encode(f)
	gotBytes, _ := wire.Encode(got)
	if !bytes.Equal(wantBytes, gotBytes) {
		t.Fatal("forwarded hs differs from sent frame")
	}
	m.setGone(fx.agentConn)
	sendFrame(t, r, fx.clientConn, fx.ip, wire.Frame{T: wire.TypeHS, Sid: fx.sid, Seq: wire.HSMsg2, Body: pubKey()})
	frames, _, err := s.Drain(context.Background(), fx.sid, relay.RoleAgent)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(frames) != 0 {
		t.Fatalf("live hs frame was stashed in OUTBOX: %d frames", len(frames))
	}
}

func TestPairWrongHash(t *testing.T) {
	_, m, r := newTestRouter(t)
	ip, conn := randIP(), "c-"+rid()
	connect(t, r, conn, ip)
	sendFrame(t, r, conn, ip, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: rid() + rid(), PubKey: pubKey()})
	if code := m.lastErrCode(conn); code != wire.CodePairNotFound {
		t.Fatalf("err = %q, want pair_not_found", code)
	}
}

func TestPairAttemptsLocked(t *testing.T) {
	s, m, r := newTestRouter(t)
	ip, ph := randIP(), rid()+rid()
	agentConn := "c-" + rid()
	connect(t, r, agentConn, ip)
	sendFrame(t, r, agentConn, ip, wire.Frame{T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: ph, PubKey: pubKey(), TTLSec: 3600})
	// Five failed attempts (claims that never complete pairing).
	for i := 0; i < relay.PairMaxAttempts; i++ {
		if _, err := s.ClaimPair(context.Background(), ph); err != nil {
			t.Fatalf("claim %d: %v", i+1, err)
		}
	}
	conn := "c-" + rid()
	connect(t, r, conn, ip)
	sendFrame(t, r, conn, ip, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: ph, PubKey: pubKey()})
	if code := m.lastErrCode(conn); code != wire.CodePairLocked {
		t.Fatalf("6th pair err = %q, want pair_locked", code)
	}
}

func TestIPRateLimited(t *testing.T) {
	_, m, r := newTestRouter(t)
	ip := randIP()
	for i := 0; i < relay.IPMaxPairAttempts; i++ {
		conn := "c-" + rid()
		connect(t, r, conn, ip)
		sendFrame(t, r, conn, ip, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: rid() + rid(), PubKey: pubKey()})
		if code := m.lastErrCode(conn); code != wire.CodePairNotFound {
			t.Fatalf("attempt %d err = %q, want pair_not_found", i+1, code)
		}
	}
	conn := "c-" + rid()
	connect(t, r, conn, ip)
	sendFrame(t, r, conn, ip, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: rid() + rid(), PubKey: pubKey()})
	if code := m.lastErrCode(conn); code != wire.CodeRateLimited {
		t.Fatalf("pair after budget err = %q, want rate_limited", code)
	}
}

func TestDataRequiresAuthed(t *testing.T) {
	_, m, r := newTestRouter(t)
	ip, conn := randIP(), "c-"+rid()
	connect(t, r, conn, ip)
	sendFrame(t, r, conn, ip, dataFrame("s"+rid(), "m"+rid(), 0, true, "x"))
	if code := m.lastErrCode(conn); code != wire.CodeUnauthenticated {
		t.Fatalf("err = %q, want unauthenticated", code)
	}
	if !m.wasClosed(conn) {
		t.Fatal("violating connection was not closed")
	}
}

func TestDataForwardsToPeer(t *testing.T) {
	_, m, r := newTestRouter(t)
	fx := setupPair(t, m, r)
	f := dataFrame(fx.sid, "m-"+rid(), 0, true, "ciphertext-bytes-§8.8")
	sendFrame(t, r, fx.clientConn, fx.ip, f)
	got, found := m.firstOfType(fx.agentConn, wire.TypeData)
	if !found {
		t.Fatalf("data not forwarded to agent (err=%q)", m.lastErrCode(fx.clientConn))
	}
	wantBytes, _ := wire.Encode(f)
	gotBytes, _ := wire.Encode(got)
	if !bytes.Equal(wantBytes, gotBytes) {
		t.Fatalf("forwarded frame differs:\nwant %s\ngot  %s", wantBytes, gotBytes)
	}
}

func TestDataGoneGoesToOutbox(t *testing.T) {
	s, m, r := newTestRouter(t)
	fx := setupPair(t, m, r)
	m.setGone(fx.agentConn)
	f := dataFrame(fx.sid, "m-"+rid(), 0, true, "stashed-ciphertext")
	sendFrame(t, r, fx.clientConn, fx.ip, f)
	frames, _, err := s.Drain(context.Background(), fx.sid, relay.RoleAgent)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("outbox has %d frames, want 1", len(frames))
	}
	wantBytes, _ := wire.Encode(f)
	gotBytes, _ := wire.Encode(frames[0])
	if !bytes.Equal(wantBytes, gotBytes) {
		t.Fatal("stashed frame differs from sent frame")
	}
}

func TestOutboxOrderPreserved(t *testing.T) {
	s, _, _ := newTestRouter(t)
	ctx := context.Background()
	base := time.Now()
	s.Now = func() time.Time { return base }
	defer func() { s.Now = nil }()
	sid := rid() + rid()
	if err := s.CreateSession(ctx, relay.SessionItem{
		Sid: sid, AgentConn: "a", ClientConn: "c",
		TkAgentHash: "h1", TkClientHash: "h2", State: relay.StateActive, TTLSec: 3600,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	// Enqueue out of order; identical ts forces mid/seq tie-breaking.
	fB := dataFrame(sid, "b", 0, true, "B")
	fA2 := dataFrame(sid, "a", 2, true, "A2")
	fA1 := dataFrame(sid, "a", 1, false, "A1")
	for _, f := range []wire.Frame{fB, fA2, fA1} {
		if err := s.Enqueue(ctx, sid, relay.RoleAgent, f); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
	}
	// A later ts must sort after the earlier group regardless of mid.
	s.Now = func() time.Time { return base.Add(2 * time.Millisecond) }
	fLate := dataFrame(sid, "0", 0, true, "LATE")
	if err := s.Enqueue(ctx, sid, relay.RoleAgent, fLate); err != nil {
		t.Fatalf("enqueue late: %v", err)
	}
	frames, sks, err := s.Drain(ctx, sid, relay.RoleAgent)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	want := []wire.Frame{fA1, fA2, fB, fLate}
	if len(frames) != len(want) {
		t.Fatalf("drained %d frames, want %d", len(frames), len(want))
	}
	for i := range want {
		if frames[i].MsgID != want[i].MsgID || frames[i].Seq != want[i].Seq {
			t.Fatalf("order[%d] = %s/%d, want %s/%d", i, frames[i].MsgID, frames[i].Seq, want[i].MsgID, want[i].Seq)
		}
	}
	if err := s.DeleteDrained(ctx, sid, sks); err != nil {
		t.Fatalf("delete drained: %v", err)
	}
	frames, _, err = s.Drain(ctx, sid, relay.RoleAgent)
	if err != nil || len(frames) != 0 {
		t.Fatalf("outbox not empty after delete: %d frames, err=%v", len(frames), err)
	}
}

func TestResumeRebindsAndDrains(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)
	f1 := dataFrame(fx.sid, "m-"+rid(), 0, false, "chunk-0")
	f2 := dataFrame(fx.sid, "m-"+rid(), 1, true, "chunk-1")
	// Same mid guarantees seq ordering even if the ms timestamp ticks.
	f2.MsgID = f1.MsgID
	for _, f := range []wire.Frame{f1, f2} {
		if err := s.Enqueue(ctx, fx.sid, relay.RoleAgent, f); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
	}
	doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))
	newConn := "c-" + rid()
	connect(t, r, newConn, fx.ip)
	sendFrame(t, r, newConn, fx.ip, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: fx.tkAgent})
	resumed, ok := m.firstOfType(newConn, wire.TypeResumed)
	if !ok {
		t.Fatalf("no resumed frame (err=%q)", m.lastErrCode(newConn))
	}
	if resumed.Sid != fx.sid || resumed.Ticket == "" || resumed.Ticket == fx.tkAgent {
		t.Fatalf("resumed must carry a fresh ticket: %+v", resumed)
	}
	si, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.AgentConn != newConn || si.TkAgentHash != ticketHash(resumed.Ticket) {
		t.Fatalf("session not rebound: agent_conn=%q", si.AgentConn)
	}
	var replayed []wire.Frame
	for _, f := range m.framesFor(newConn) {
		if f.T == wire.TypeData {
			replayed = append(replayed, f)
		}
	}
	if len(replayed) != 2 || replayed[0].Seq != 0 || replayed[1].Seq != 1 {
		t.Fatalf("outbox replay wrong: %+v", replayed)
	}
	frames, _, err := s.Drain(ctx, fx.sid, relay.RoleAgent)
	if err != nil || len(frames) != 0 {
		t.Fatalf("outbox not cleared after resume: %d frames err=%v", len(frames), err)
	}
}

func TestResumeBadTicket(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)
	before, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	conn := "c-" + rid()
	connect(t, r, conn, fx.ip)
	sendFrame(t, r, conn, fx.ip, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: "wrong-ticket"})
	if code := m.lastErrCode(conn); code != wire.CodeBadTicket {
		t.Fatalf("err = %q, want bad_ticket", code)
	}
	after, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session after: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("SESS# modified by bad ticket:\nbefore %+v\nafter  %+v", before, after)
	}
	// Unknown sid → session_not_found.
	conn2 := "c-" + rid()
	connect(t, r, conn2, fx.ip)
	sendFrame(t, r, conn2, fx.ip, wire.Frame{T: wire.TypeResume, V: wire.ProtocolVersion, Sid: rid() + rid(), Ticket: fx.tkAgent})
	if code := m.lastErrCode(conn2); code != wire.CodeSessionNotFound {
		t.Fatalf("unknown sid err = %q, want session_not_found", code)
	}
}

func TestPingNoStoreWrite(t *testing.T) {
	ep := ddbEndpoint(t)
	ensureTable(t, ep)
	var writes int64
	cfg := aws.Config{Region: "us-east-1"}
	cfg.APIOptions = append(cfg.APIOptions, func(stack *middleware.Stack) error {
		return stack.Finalize.Add(middleware.FinalizeMiddlewareFunc("count-writes",
			func(ctx context.Context, in middleware.FinalizeInput, next middleware.FinalizeHandler) (middleware.FinalizeOutput, middleware.Metadata, error) {
				switch middleware.GetOperationName(ctx) {
				case "PutItem", "UpdateItem", "DeleteItem", "BatchWriteItem":
					atomic.AddInt64(&writes, 1)
				}
				return next.HandleFinalize(ctx, in)
			}), middleware.After)
	})
	s := relay.New(cfg, testTable)
	m := &mockPoster{gone: map[string]bool{}}
	r := &Router{Store: s, SessionTTLSec: 3600, Posters: func(string, string) ConnectionPoster { return m }}
	// §3.2 allows ping only in pending/authed; pair first, then snapshot.
	fx := setupPair(t, m, r)
	before := atomic.LoadInt64(&writes)
	if before == 0 {
		t.Fatal("counting mock saw no write for $connect; middleware not wired")
	}
	sendFrame(t, r, fx.clientConn, fx.ip, wire.Frame{T: wire.TypePing})
	if _, ok := m.firstOfType(fx.clientConn, wire.TypePong); !ok {
		t.Fatalf("no pong (err=%q)", m.lastErrCode(fx.clientConn))
	}
	if after := atomic.LoadInt64(&writes); after != before {
		t.Fatalf("ping caused %d store writes, want 0", after-before)
	}
}

func TestPingRejectsMissingSession(t *testing.T) {
	s, m, r := newTestRouter(t)
	fx := setupPair(t, m, r)
	if err := s.CloseSession(context.Background(), fx.sid); err != nil {
		t.Fatalf("close session: %v", err)
	}
	sendFrame(t, r, fx.clientConn, fx.ip, wire.Frame{T: wire.TypePing})
	if code := m.lastErrCode(fx.clientConn); code != wire.CodeSessionNotFound {
		t.Fatalf("ping err = %q, want session_not_found", code)
	}
	if _, ok := m.firstOfType(fx.clientConn, wire.TypePong); ok {
		t.Fatal("missing session still received pong")
	}
}

func TestByeClosesSession(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)
	if err := s.Enqueue(ctx, fx.sid, relay.RoleClient, dataFrame(fx.sid, "m-"+rid(), 0, true, "stashed")); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	sendFrame(t, r, fx.agentConn, fx.ip, wire.Frame{T: wire.TypeBye, Msg: "ttl expired"})
	if _, ok := m.firstOfType(fx.clientConn, wire.TypeBye); !ok {
		t.Fatal("bye not forwarded to client")
	}
	if _, err := s.GetSession(ctx, fx.sid); !errors.Is(err, relay.ErrNoSession) {
		t.Fatalf("session still present: %v", err)
	}
	frames, _, err := s.Drain(ctx, fx.sid, relay.RoleClient)
	if err != nil || len(frames) != 0 {
		t.Fatalf("outbox survived CloseSession: %d frames err=%v", len(frames), err)
	}
	db := localDB(ddbEndpoint(t))
	out, err := db.Query(ctx, &dynamodb.QueryInput{
		TableName:              aws.String(testTable),
		Select:                 ddbtypes.SelectCount,
		KeyConditionExpression: aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
			":pk": &ddbtypes.AttributeValueMemberS{Value: relay.SessPK(fx.sid)},
		},
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if out.Count != 0 {
		t.Fatalf("%d items remain under SESS# after bye", out.Count)
	}
}

func TestLogsNeverContainBody(t *testing.T) {
	var buf bytes.Buffer
	oldOut, oldLevel := logOut, logLevel
	logOut, logLevel = &buf, "debug"
	defer func() { logOut, logLevel = oldOut, oldLevel }()

	_, m, r := newTestRouter(t)
	fx := setupPair(t, m, r)
	secret := "TOP-SECRET-COMMAND-OUTPUT-7f3a9c"
	f := dataFrame(fx.sid, "m-"+rid(), 0, true, secret)
	sendFrame(t, r, fx.clientConn, fx.ip, f)
	// Exercise an error path too.
	conn := "c-" + rid()
	connect(t, r, conn, fx.ip)
	sendFrame(t, r, conn, fx.ip, wire.Frame{T: wire.TypePair, V: wire.ProtocolVersion, PairHash: rid() + rid(), PubKey: pubKey()})
	// Direct assertion of the whitelist guard against a caller mistake.
	logJSON(map[string]any{"route": "test", "b": f.Body, "body": secret, "tk": fx.tkAgent})

	out := buf.String()
	for _, leak := range []string{f.Body, secret, fx.tkAgent, fx.tkClient} {
		if strings.Contains(out, leak) {
			t.Fatalf("log leaked sensitive content %q:\n%s", leak, out)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var v map[string]any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatalf("log line is not single-line JSON: %q", line)
		}
	}
}

// ---- long-session lease (requirement 4.2 / 4.4 / 4.5 / 4.6) ----

// TestPairEchoesLongOnBothSides: a hello with long=true yields a leased
// session record and BOTH paired frames echo long.
func TestPairEchoesLongOnBothSides(t *testing.T) {
	s, m, r := newTestRouter(t)
	fx := setupPairMode(t, m, r, true)
	af, _ := m.firstOfType(fx.agentConn, wire.TypePaired)
	cf, _ := m.firstOfType(fx.clientConn, wire.TypePaired)
	if !af.Long || !cf.Long {
		t.Fatalf("paired must echo long on both sides: agent=%v client=%v", af.Long, cf.Long)
	}
	si, err := s.GetSession(context.Background(), fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if !si.Long {
		t.Fatal("session record must be marked long")
	}
	want := time.Now().Unix() + r.leaseSec()
	if si.Exp < want-5 || si.Exp > want+5 {
		t.Fatalf("long session exp = %d, want ≈ now+LeaseSec (%d)", si.Exp, want)
	}
}

// TestPairShortSessionUnchanged: without hello.long nothing changes — no
// long echo and exp = now + ttl + grace.
func TestPairShortSessionUnchanged(t *testing.T) {
	s, m, r := newTestRouter(t)
	fx := setupPair(t, m, r)
	af, _ := m.firstOfType(fx.agentConn, wire.TypePaired)
	cf, _ := m.firstOfType(fx.clientConn, wire.TypePaired)
	if af.Long || cf.Long {
		t.Fatalf("short session must not echo long: agent=%v client=%v", af.Long, cf.Long)
	}
	si, err := s.GetSession(context.Background(), fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if si.Long {
		t.Fatal("short session record must not be marked long")
	}
	want := time.Now().Unix() + r.SessionTTLSec + int64(relay.SessionGrace.Seconds())
	if si.Exp < want-5 || si.Exp > want+5 {
		t.Fatalf("short session exp = %d, want ≈ now+ttl+grace (%d)", si.Exp, want)
	}
}

// TestResumeEchoesLongAndRenews: after both ends detach the record expires
// at now+DetachedGrace; a resume echoes long and restores the full lease.
func TestResumeEchoesLongAndRenews(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPairMode(t, m, r, true)
	doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))
	doHandle(t, r, wsEvent("$disconnect", fx.clientConn, fx.ip, ""))
	si, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session after both detached: %v", err)
	}
	pressed := time.Now().Unix() + int64(relay.DetachedGrace.Seconds())
	if si.Exp > pressed+5 {
		t.Fatalf("both detached did not press exp: %d, want <= %d", si.Exp, pressed)
	}

	newConn := "c-" + rid()
	connect(t, r, newConn, fx.ip)
	sendFrame(t, r, newConn, fx.ip, wire.Frame{
		T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: fx.tkAgent,
	})
	resumed, ok := m.firstOfType(newConn, wire.TypeResumed)
	if !ok {
		t.Fatalf("no resumed frame (err=%q)", m.lastErrCode(newConn))
	}
	if !resumed.Long {
		t.Fatal("resumed must echo long")
	}
	si, err = s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session after resume: %v", err)
	}
	want := time.Now().Unix() + r.leaseSec()
	if si.Exp < want-5 || si.Exp > want+5 {
		t.Fatalf("resume did not renew: exp = %d, want ≈ %d", si.Exp, want)
	}
}

// TestResumeShortSessionDoesNotRenew: the short-lived path keeps its fixed
// expiry across a resume.
func TestResumeShortSessionDoesNotRenew(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)
	before, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))
	newConn := "c-" + rid()
	connect(t, r, newConn, fx.ip)
	sendFrame(t, r, newConn, fx.ip, wire.Frame{
		T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: fx.tkAgent,
	})
	resumed, ok := m.firstOfType(newConn, wire.TypeResumed)
	if !ok {
		t.Fatalf("no resumed frame (err=%q)", m.lastErrCode(newConn))
	}
	if resumed.Long {
		t.Fatal("short session must not echo long on resumed")
	}
	after, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session after resume: %v", err)
	}
	if after.Exp != before.Exp {
		t.Fatalf("short session exp changed on resume: %d -> %d", before.Exp, after.Exp)
	}
}

// TestDataAndPingRenewLongSession: activity renews the lease once less than
// half of it is left, and back-to-back activity is throttled away.
func TestDataAndPingRenewLongSession(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPairMode(t, m, r, true)

	base := time.Now()
	var offset time.Duration
	s.Now = func() time.Time { return base.Add(offset) }
	half := time.Duration(r.leaseSec()/2+60) * time.Second

	// data renews the session AND the calling connection record
	offset = half
	want := s.LeaseExpiry()
	sendFrame(t, r, fx.clientConn, fx.ip, dataFrame(fx.sid, "m-"+rid(), 0, true, "x"))
	after, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if after.Exp != want {
		t.Fatalf("data did not renew: exp = %d, want %d", after.Exp, want)
	}
	ci, err := s.GetConn(ctx, fx.clientConn)
	if err != nil {
		t.Fatalf("get conn: %v", err)
	}
	if ci.Exp != want {
		t.Fatalf("connection record was not renewed: exp = %d, want %d", ci.Exp, want)
	}

	// immediate repeat activity must be throttled (no new write)
	sendFrame(t, r, fx.clientConn, fx.ip, dataFrame(fx.sid, "m-"+rid(), 0, true, "y"))
	again, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if again.Exp != want {
		t.Fatalf("renewal was not throttled: exp = %d, want %d", again.Exp, want)
	}

	// ping renews once the lease has run down again
	offset = 2 * half
	want2 := s.LeaseExpiry()
	sendFrame(t, r, fx.clientConn, fx.ip, wire.Frame{T: wire.TypePing})
	if _, ok := m.firstOfType(fx.clientConn, wire.TypePong); !ok {
		t.Fatalf("no pong (err=%q)", m.lastErrCode(fx.clientConn))
	}
	afterPing, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session after ping: %v", err)
	}
	if afterPing.Exp != want2 {
		t.Fatalf("ping did not renew: exp = %d, want %d", afterPing.Exp, want2)
	}
}

// TestShortSessionNeverRenewed: activity on a short-lived session must leave
// its fixed exp alone (requirement 4.4).
func TestShortSessionNeverRenewed(t *testing.T) {
	s, m, r := newTestRouter(t)
	ctx := context.Background()
	fx := setupPair(t, m, r)
	before, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}

	base := time.Now()
	s.Now = func() time.Time { return base.Add(time.Duration(r.leaseSec()/2+60) * time.Second) }
	sendFrame(t, r, fx.clientConn, fx.ip, dataFrame(fx.sid, "m-"+rid(), 0, true, "x"))
	sendFrame(t, r, fx.clientConn, fx.ip, wire.Frame{T: wire.TypePing})
	after, err := s.GetSession(ctx, fx.sid)
	if err != nil {
		t.Fatalf("get session after activity: %v", err)
	}
	if after.Exp != before.Exp {
		t.Fatalf("short session was renewed: %d -> %d", before.Exp, after.Exp)
	}
}

// TestConnectBudgetIsIndependent: more dials than the hello budget must all
// get a CONN# record — $connect no longer spends the hello budget.
func TestConnectBudgetIsIndependent(t *testing.T) {
	s, _, r := newTestRouter(t)
	ip := randIP()
	for i := 0; i < relay.HelloMaxPerIP+5; i++ {
		conn := "c-" + rid()
		connect(t, r, conn, ip)
		if _, err := s.GetConn(context.Background(), conn); err != nil {
			t.Fatalf("dial %d was rejected by the hello budget: %v", i+1, err)
		}
	}
}

// TestResumeDialDoesNotConsumeHelloBudget: with the hello budget exhausted,
// a resume dial + resume frame must still succeed (requirement 4.5).
func TestResumeDialDoesNotConsumeHelloBudget(t *testing.T) {
	_, m, r := newTestRouter(t)
	fx := setupPair(t, m, r) // already spent one hello of this IP
	for i := 0; i < relay.HelloMaxPerIP-1; i++ {
		conn := "c-" + rid()
		connect(t, r, conn, fx.ip)
		sendFrame(t, r, conn, fx.ip, wire.Frame{
			T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: rid() + rid(), TTLSec: 3600,
		})
		if _, ok := m.firstOfType(conn, wire.TypeHelloOK); !ok {
			t.Fatalf("hello %d rejected early (err=%q)", i+1, m.lastErrCode(conn))
		}
	}
	// The hello budget is now spent.
	conn := "c-" + rid()
	connect(t, r, conn, fx.ip)
	sendFrame(t, r, conn, fx.ip, wire.Frame{
		T: wire.TypeHello, V: wire.ProtocolVersion, PairHash: rid() + rid(), TTLSec: 3600,
	})
	if code := m.lastErrCode(conn); code != wire.CodeRateLimited {
		t.Fatalf("hello after budget err = %q, want rate_limited", code)
	}

	// A resume dial + resume frame must still work.
	doHandle(t, r, wsEvent("$disconnect", fx.agentConn, fx.ip, ""))
	newConn := "c-" + rid()
	connect(t, r, newConn, fx.ip)
	sendFrame(t, r, newConn, fx.ip, wire.Frame{
		T: wire.TypeResume, V: wire.ProtocolVersion, Sid: fx.sid, Ticket: fx.tkAgent,
	})
	if _, ok := m.firstOfType(newConn, wire.TypeResumed); !ok {
		t.Fatalf("resume rejected after hello budget exhausted (err=%q)", m.lastErrCode(newConn))
	}
}
