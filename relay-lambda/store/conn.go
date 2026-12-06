package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// ConnItem is the connection record (design.md §8.2 row 4).
type ConnItem struct {
	PK       string `dynamodbav:"pk"`
	SK       string `dynamodbav:"sk"`
	Sid      string `dynamodbav:"sid"`
	Role     string `dynamodbav:"role"`
	State    string `dynamodbav:"state"`
	PairHash string `dynamodbav:"pair_hash"`
	Exp      int64  `dynamodbav:"exp"`
}

// PutConn creates the unauthenticated connection record on $connect with
// state=new and exp=now+ttl (the handler passes ConnAuthWindow).
func (s *Store) PutConn(ctx context.Context, connID string, ttl time.Duration) error {
	item, err := attributevalue.MarshalMap(ConnItem{
		PK:    ConnPK(connID),
		SK:    skMeta,
		State: ConnNew,
		Exp:   s.now().Add(ttl).Unix(),
	})
	if err != nil {
		return fmt.Errorf("store: marshal conn: %w", err)
	}
	_, err = s.db.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(s.table),
		Item:      item,
	})
	if err != nil {
		return fmt.Errorf("store: put conn: %w", err)
	}
	return nil
}

// GetConn reads the connection record. Missing OR expired returns ErrNoConn:
// the auth window is enforced here explicitly, never by DynamoDB TTL
// (design.md §8.2 note — TTL is hygiene, not a security timer).
func (s *Store) GetConn(ctx context.Context, connID string) (ConnItem, error) {
	out, err := s.db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(s.table),
		ConsistentRead: aws.Bool(true),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: ConnPK(connID)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
	})
	if err != nil {
		return ConnItem{}, fmt.Errorf("store: get conn: %w", err)
	}
	if out.Item == nil {
		return ConnItem{}, ErrNoConn
	}
	var ci ConnItem
	if err := attributevalue.UnmarshalMap(out.Item, &ci); err != nil {
		return ConnItem{}, fmt.Errorf("store: unmarshal conn: %w", err)
	}
	if ci.Exp <= s.now().Unix() {
		return ConnItem{}, ErrNoConn
	}
	return ci, nil
}

// PendingConn moves a connection to state=pending after a successful hello
// and extends its expiry to the pairing slot's expiry (the agent may wait up
// to PairCodeTTL for the client). Small addition beyond the §8.3 list.
func (s *Store) PendingConn(ctx context.Context, connID, pairHash string, exp int64) error {
	_, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: ConnPK(connID)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #state = :pending, pair_hash = :ph, exp = :exp"),
		ConditionExpression: aws.String("attribute_exists(pk)"),
		ExpressionAttributeNames: map[string]string{
			"#state": "state",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pending": &types.AttributeValueMemberS{Value: ConnPending},
			":ph":      &types.AttributeValueMemberS{Value: pairHash},
			":exp":     &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", exp)},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return ErrNoConn
	}
	if err != nil {
		return fmt.Errorf("store: pending conn: %w", err)
	}
	return nil
}

// RenewConn extends a long-lived session's connection record to exp under
// the same natural throttle as RenewSession: the write only lands when the
// stored exp has dropped below exp-LeaseSec/2. Without it a long session
// that stays on ONE WebSocket would lose its CONN# record after LeaseSec and
// every later frame would be rejected as unauthenticated. Best effort: a
// failed condition (fresh record, or already gone) is not an error.
func (s *Store) RenewConn(ctx context.Context, connID string, exp int64) error {
	threshold := exp - s.leaseSec()/2
	_, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: ConnPK(connID)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #exp = :exp"),
		ConditionExpression: aws.String("attribute_exists(pk) AND #exp < :threshold"),
		ExpressionAttributeNames: map[string]string{
			"#exp": "exp",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":exp":       &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", exp)},
			":threshold": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", threshold)},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: renew conn: %w", err)
	}
	return nil
}

// AuthConn marks the connection authed, binds sid/role and extends exp to
// the session expiry.
func (s *Store) AuthConn(ctx context.Context, connID, sid, role string, exp int64) error {
	_, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: ConnPK(connID)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET sid = :sid, #role = :role, #state = :authed, exp = :exp"),
		ConditionExpression: aws.String("attribute_exists(pk)"),
		ExpressionAttributeNames: map[string]string{
			"#role":  "role",
			"#state": "state",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":sid":    &types.AttributeValueMemberS{Value: sid},
			":role":   &types.AttributeValueMemberS{Value: role},
			":authed": &types.AttributeValueMemberS{Value: ConnAuthed},
			":exp":    &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", exp)},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return ErrNoConn
	}
	if err != nil {
		return fmt.Errorf("store: auth conn: %w", err)
	}
	return nil
}

// DeleteConn removes the connection record on $disconnect.
func (s *Store) DeleteConn(ctx context.Context, connID string) error {
	_, err := s.db.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: ConnPK(connID)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
	})
	if err != nil {
		return fmt.Errorf("store: delete conn: %w", err)
	}
	return nil
}

// LingerConn keeps an existing connection record readable for ttl instead of
// deleting it, so a frame the endpoint sent before the socket closed can still
// be processed after $disconnect (see ConnByeGrace). A missing record is not an
// error: there is nothing left to linger.
func (s *Store) LingerConn(ctx context.Context, connID string, ttl time.Duration) error {
	_, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: ConnPK(connID)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #exp = :exp"),
		ConditionExpression: aws.String("attribute_exists(pk)"),
		ExpressionAttributeNames: map[string]string{
			"#exp": "exp",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":exp": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", s.now().Add(ttl).Unix())},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: linger conn: %w", err)
	}
	return nil
}
