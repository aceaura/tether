package store

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/aceaura/tether/internal/wire"
)

// outboxItem is the stashed-chunk item (design.md §8.2 row 3). frame holds
// the complete frame JSON — ciphertext only, never plaintext.
type outboxItem struct {
	PK    string `dynamodbav:"pk"`
	SK    string `dynamodbav:"sk"`
	Frame string `dynamodbav:"frame"`
	Exp   int64  `dynamodbav:"exp"`
}

// Enqueue stashes one frame for a detached peer. The per-session cap
// OutboxMaxItems is a hard bound: on overflow the oldest chunks (across
// both roles) are dropped to make room and the eviction is logged —
// Enqueue never errors the sender for overflow (design.md §8.2 溢出降级,
// task 18). A dropped chunk surfaces at the receiver as a reassembly
// timeout instead of unbounded growth.
func (s *Store) Enqueue(ctx context.Context, sid, role string, f wire.Frame) error {
	// Count all OUTBOX# items of the session (the cap is per session).
	count, err := s.countOutbox(ctx, sid)
	if err != nil {
		return err
	}
	if count >= OutboxMaxItems {
		excess := count - OutboxMaxItems + 1
		keys, kerr := s.oldestOutboxKeys(ctx, sid, excess)
		if kerr != nil {
			return kerr
		}
		if derr := s.batchDelete(ctx, keys); derr != nil {
			return derr
		}
		// Structured log only — never frame content (requirement 8.10).
		s.logf(map[string]any{
			"sid": sid, "role": role, "action": "outbox_evict",
			"result": "ok", "size": len(keys),
		})
	}
	b, err := wire.Encode(f)
	if err != nil {
		return fmt.Errorf("store: encode outbox frame: %w", err)
	}
	now := s.now()
	item, err := attributevalue.MarshalMap(outboxItem{
		PK:    SessPK(sid),
		SK:    OutboxSK(role, now, f.MsgID, f.Seq),
		Frame: string(b),
		Exp:   now.Add(OutboxTTL).Unix(),
	})
	if err != nil {
		return fmt.Errorf("store: marshal outbox: %w", err)
	}
	_, err = s.db.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(s.table),
		Item:      item,
	})
	if err != nil {
		return fmt.Errorf("store: enqueue: %w", err)
	}
	return nil
}

func (s *Store) countOutbox(ctx context.Context, sid string) (int, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(s.table),
		Select:                 types.SelectCount,
		KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :prefix)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":     &types.AttributeValueMemberS{Value: SessPK(sid)},
			":prefix": &types.AttributeValueMemberS{Value: outboxPrefix},
		},
	}
	total := 0
	for {
		out, err := s.db.Query(ctx, in)
		if err != nil {
			return 0, fmt.Errorf("store: count outbox: %w", err)
		}
		total += int(out.Count)
		if out.LastEvaluatedKey == nil {
			break
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
	return total, nil
}

// oldestOutboxKeys returns the n oldest OUTBOX keys of the session across
// both roles (ScanIndexForward=true: lexicographic order = delivery order).
func (s *Store) oldestOutboxKeys(ctx context.Context, sid string, n int) ([]map[string]types.AttributeValue, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(s.table),
		ScanIndexForward:       aws.Bool(true),
		Limit:                  aws.Int32(int32(n)),
		ProjectionExpression:   aws.String("pk, sk"),
		KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :prefix)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":     &types.AttributeValueMemberS{Value: SessPK(sid)},
			":prefix": &types.AttributeValueMemberS{Value: outboxPrefix},
		},
	}
	var keys []map[string]types.AttributeValue
	for len(keys) < n {
		out, err := s.db.Query(ctx, in)
		if err != nil {
			return nil, fmt.Errorf("store: query oldest outbox: %w", err)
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

// Drain returns the role's stashed frames in delivery order
// (ScanIndexForward=true over the ordered OUTBOX sort keys), together with
// their sort keys for DeleteDrained. The sks return value is a small
// addition to the §8.3 sketch: the handler needs the keys to delete exactly
// what it delivered.
func (s *Store) Drain(ctx context.Context, sid, role string) ([]wire.Frame, []string, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(s.table),
		ScanIndexForward:       aws.Bool(true),
		KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :prefix)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":     &types.AttributeValueMemberS{Value: SessPK(sid)},
			":prefix": &types.AttributeValueMemberS{Value: outboxRolePrefix(role)},
		},
	}
	var frames []wire.Frame
	var sks []string
	for {
		out, err := s.db.Query(ctx, in)
		if err != nil {
			return nil, nil, fmt.Errorf("store: drain: %w", err)
		}
		for _, item := range out.Items {
			var oi outboxItem
			if err := attributevalue.UnmarshalMap(item, &oi); err != nil {
				return nil, nil, fmt.Errorf("store: unmarshal outbox: %w", err)
			}
			f, err := wire.Decode([]byte(oi.Frame))
			if err != nil {
				return nil, nil, fmt.Errorf("store: decode outbox frame: %w", err)
			}
			frames = append(frames, f)
			sks = append(sks, oi.SK)
		}
		if out.LastEvaluatedKey == nil {
			break
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
	return frames, sks, nil
}

// DeleteDrained batch-deletes the delivered chunks (25 per BatchWriteItem).
// DeleteRequest tolerates not-found keys, so re-deleting is a safe no-op —
// the basis of idempotent partial-delivery retry (task 18).
func (s *Store) DeleteDrained(ctx context.Context, sid string, sks []string) error {
	keys := make([]map[string]types.AttributeValue, 0, len(sks))
	for _, sk := range sks {
		keys = append(keys, map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
			"sk": &types.AttributeValueMemberS{Value: sk},
		})
	}
	return s.batchDelete(ctx, keys)
}
