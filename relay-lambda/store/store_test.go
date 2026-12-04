package store

import (
	"context"
	"errors"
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
