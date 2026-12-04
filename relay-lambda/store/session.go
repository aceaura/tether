package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// SessionItem is the session record (design.md §8.2 row 2). Sid and TTLSec
// are inputs only; the stored attributes are exactly the §8.2 shape.
type SessionItem struct {
	PK           string `dynamodbav:"pk"`
	SK           string `dynamodbav:"sk"`
	AgentConn    string `dynamodbav:"agent_conn"`
	ClientConn   string `dynamodbav:"client_conn"`
	TkAgentHash  string `dynamodbav:"tk_agent_hash"`
	TkClientHash string `dynamodbav:"tk_client_hash"`
	State        string `dynamodbav:"state"`
	Created      int64  `dynamodbav:"created"`
	Exp          int64  `dynamodbav:"exp"`

	Sid    string `dynamodbav:"-"`
	TTLSec int64  `dynamodbav:"-"`
}

// CreateSession writes the session record (both ticket hashes included).
// Created defaults to now; Exp defaults to now + TTLSec + SessionGrace.
func (s *Store) CreateSession(ctx context.Context, si SessionItem) error {
	now := s.now().Unix()
	si.PK = SessPK(si.Sid)
	si.SK = skMeta
	if si.Created == 0 {
		si.Created = now
	}
	if si.Exp == 0 {
		si.Exp = now + si.TTLSec + int64(SessionGrace.Seconds())
	}
	item, err := attributevalue.MarshalMap(si)
	if err != nil {
		return fmt.Errorf("store: marshal session: %w", err)
	}
	_, err = s.db.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(s.table),
		Item:      item,
	})
	if err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	return nil
}

// GetSession reads the session; missing or expired returns ErrNoSession.
func (s *Store) GetSession(ctx context.Context, sid string) (SessionItem, error) {
	out, err := s.db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(s.table),
		ConsistentRead: aws.Bool(true),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
	})
	if err != nil {
		return SessionItem{}, fmt.Errorf("store: get session: %w", err)
	}
	if out.Item == nil {
		return SessionItem{}, ErrNoSession
	}
	var si SessionItem
	if err := attributevalue.UnmarshalMap(out.Item, &si); err != nil {
		return SessionItem{}, fmt.Errorf("store: unmarshal session: %w", err)
	}
	si.Sid = strings.TrimPrefix(si.PK, sessPrefix)
	if si.Exp <= s.now().Unix() {
		return SessionItem{}, ErrNoSession
	}
	return si, nil
}

func roleAttrs(role string) (connAttr, tkAttr, detached string, err error) {
	switch role {
	case RoleAgent:
		return "agent_conn", "tk_agent_hash", StateAgentDetached, nil
	case RoleClient:
		return "client_conn", "tk_client_hash", StateClientDetached, nil
	default:
		return "", "", "", fmt.Errorf("store: unknown role %q", role)
	}
}

// RebindConn swaps the connection id and ticket hash for one role on resume.
// The update is conditioned on the OLD ticket hash matching, so a replayed
// ticket cannot rebind twice. oldTicketHash is an extra parameter beyond the
// §8.3 sketch precisely to enforce that condition atomically.
func (s *Store) RebindConn(ctx context.Context, sid, role, connID, oldTicketHash, newTicketHash string) error {
	connAttr, tkAttr, detached, err := roleAttrs(role)
	if err != nil {
		return err
	}
	_, err = s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #conn = :conn, #tk = :new"),
		ConditionExpression: aws.String("attribute_exists(pk) AND #tk = :old"),
		ExpressionAttributeNames: map[string]string{
			"#conn": connAttr,
			"#tk":   tkAttr,
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":conn": &types.AttributeValueMemberS{Value: connID},
			":new":  &types.AttributeValueMemberS{Value: newTicketHash},
			":old":  &types.AttributeValueMemberS{Value: oldTicketHash},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		// Distinguish "session gone" from "ticket mismatch".
		if _, gerr := s.GetSession(ctx, sid); errors.Is(gerr, ErrNoSession) {
			return ErrNoSession
		}
		return ErrBadTicket
	}
	if err != nil {
		return fmt.Errorf("store: rebind conn: %w", err)
	}
	// Best effort: if this role was the detached one, the session is whole
	// again. Conditional so the other role's detached flag is never cleared.
	_, err = s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #state = :active"),
		ConditionExpression: aws.String("#state = :detached"),
		ExpressionAttributeNames: map[string]string{
			"#state": "state",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":active":   &types.AttributeValueMemberS{Value: StateActive},
			":detached": &types.AttributeValueMemberS{Value: detached},
		},
	})
	if err != nil && !errors.As(err, &ccf) {
		return fmt.Errorf("store: rebind state: %w", err)
	}
	return nil
}

// MarkDetached clears the role's connection and flags the session state on
// $disconnect. A missing session is not an error (it may already be closed).
func (s *Store) MarkDetached(ctx context.Context, sid, role string) error {
	connAttr, _, detached, err := roleAttrs(role)
	if err != nil {
		return err
	}
	_, err = s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #conn = :empty, #state = :detached"),
		ConditionExpression: aws.String("attribute_exists(pk)"),
		ExpressionAttributeNames: map[string]string{
			"#conn":  connAttr,
			"#state": "state",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":empty":    &types.AttributeValueMemberS{Value: ""},
			":detached": &types.AttributeValueMemberS{Value: detached},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: mark detached: %w", err)
	}
	return nil
}

// CloseSession deletes the session record and all of its stashed chunks.
// It is idempotent (task 18): keys are scoped to the SESS#<sid> partition
// so nothing else is ever touched, DeleteRequest tolerates not-found keys,
// and an already-empty session is a no-op. A bounded re-sweep catches
// chunks enqueued by a racing onData between query and delete.
func (s *Store) CloseSession(ctx context.Context, sid string) error {
	const maxSweeps = 3 // bound the race retry; onData checks GetSession first
	for sweep := 0; ; sweep++ {
		keys, err := s.queryKeys(ctx, SessPK(sid), "")
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			return nil
		}
		if sweep >= maxSweeps {
			return fmt.Errorf("store: close session: items remain after %d sweeps", maxSweeps)
		}
		if err := s.batchDelete(ctx, keys); err != nil {
			return err
		}
	}
}

// queryKeys collects the primary keys of all items under pk whose sk starts
// with prefix (empty prefix = all items).
func (s *Store) queryKeys(ctx context.Context, pk, prefix string) ([]map[string]types.AttributeValue, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(s.table),
		ProjectionExpression:   aws.String("pk, sk"),
		KeyConditionExpression: aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": &types.AttributeValueMemberS{Value: pk},
		},
	}
	if prefix != "" {
		in.KeyConditionExpression = aws.String("pk = :pk AND begins_with(sk, :prefix)")
		in.ExpressionAttributeValues[":prefix"] = &types.AttributeValueMemberS{Value: prefix}
	}
	var keys []map[string]types.AttributeValue
	for {
		out, err := s.db.Query(ctx, in)
		if err != nil {
			return nil, fmt.Errorf("store: query keys: %w", err)
		}
		for _, item := range out.Items {
			keys = append(keys, map[string]types.AttributeValue{"pk": item["pk"], "sk": item["sk"]})
		}
		if out.LastEvaluatedKey == nil {
			break
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
	return keys, nil
}

// batchDelete deletes keys via BatchWriteItem in batches of 25.
func (s *Store) batchDelete(ctx context.Context, keys []map[string]types.AttributeValue) error {
	const batchSize = 25 // DynamoDB BatchWriteItem hard limit
	for len(keys) > 0 {
		n := batchSize
		if n > len(keys) {
			n = len(keys)
		}
		batch := keys[:n]
		keys = keys[n:]
		reqs := make([]types.WriteRequest, 0, len(batch))
		for _, k := range batch {
			reqs = append(reqs, types.WriteRequest{DeleteRequest: &types.DeleteRequest{Key: k}})
		}
		unprocessed := map[string][]types.WriteRequest{s.table: reqs}
		for attempt := 0; attempt < 3 && len(unprocessed[s.table]) > 0; attempt++ {
			out, err := s.db.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{RequestItems: unprocessed})
			if err != nil {
				return fmt.Errorf("store: batch delete: %w", err)
			}
			unprocessed = out.UnprocessedItems
		}
		if len(unprocessed[s.table]) > 0 {
			return fmt.Errorf("store: batch delete: %d unprocessed items", len(unprocessed[s.table]))
		}
	}
	return nil
}
