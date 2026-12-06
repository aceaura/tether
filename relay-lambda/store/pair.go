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

// PairItem is the pairing-slot item (design.md §8.2 row 1). Since v2 the sid
// is generated at hello time (the Noise prologue binds it) and hs_msg1 holds
// the agent's stashed Noise msg1; no public key is stored anymore.
type PairItem struct {
	PK        string `dynamodbav:"pk"`
	SK        string `dynamodbav:"sk"`
	AgentConn string `dynamodbav:"agent_conn"`
	Sid       string `dynamodbav:"sid"`
	HSMsg1    string `dynamodbav:"hs_msg1"`
	TTLSec    int64  `dynamodbav:"ttl_sec"`
	Attempts  int    `dynamodbav:"attempts"`
	Exp       int64  `dynamodbav:"exp"`
	// Long carries the agent's hello.long request from hello to pair; the
	// session record created at pair time then gets a renewable lease
	// instead of the fixed ttl+grace expiry.
	Long bool `dynamodbav:"long"`
}

// CreatePair conditionally writes the pairing slot (attribute_not_exists(pk)).
// A collision returns ErrPairExists; the existing slot is never overwritten.
// pairTTLSec is the agent-requested validity; 0 keeps PairCodeTTL. long is the
// agent-requested session mode (hello.long).
func (s *Store) CreatePair(ctx context.Context, pairHash, agentConn, sid string, ttlSec, pairTTLSec int64, long bool) error {
	ttl := PairCodeTTL
	if pairTTLSec > 0 {
		ttl = time.Duration(pairTTLSec) * time.Second
	}
	item, err := attributevalue.MarshalMap(PairItem{
		PK:        PairPK(pairHash),
		SK:        skMeta,
		AgentConn: agentConn,
		Sid:       sid,
		TTLSec:    ttlSec,
		Attempts:  0,
		Exp:       s.now().Add(ttl).Unix(),
		Long:      long,
	})
	if err != nil {
		return fmt.Errorf("store: marshal pair: %w", err)
	}
	_, err = s.db.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           aws.String(s.table),
		Item:                item,
		ConditionExpression: aws.String("attribute_not_exists(pk)"),
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return ErrPairExists
	}
	if err != nil {
		return fmt.Errorf("store: create pair: %w", err)
	}
	return nil
}

// ClaimPair fetches the slot and atomically increments attempts. Beyond
// PairMaxAttempts it returns ErrPairLocked; a missing/expired slot returns
// ErrPairNotFound.
func (s *Store) ClaimPair(ctx context.Context, pairHash string) (PairItem, error) {
	out, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: PairPK(pairHash)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("ADD attempts :one"),
		ConditionExpression: aws.String("attribute_exists(pk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":one": &types.AttributeValueMemberN{Value: "1"},
		},
		ReturnValues: types.ReturnValueAllNew,
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return PairItem{}, ErrPairNotFound
	}
	if err != nil {
		return PairItem{}, fmt.Errorf("store: claim pair: %w", err)
	}
	var pi PairItem
	if err := attributevalue.UnmarshalMap(out.Attributes, &pi); err != nil {
		return PairItem{}, fmt.Errorf("store: unmarshal pair: %w", err)
	}
	// TTL deletion is eventually consistent; enforce expiry explicitly.
	if pi.Exp <= s.now().Unix() {
		return PairItem{}, ErrPairNotFound
	}
	if pi.Attempts > PairMaxAttempts {
		return PairItem{}, ErrPairLocked
	}
	return pi, nil
}

// SetPairHS stashes the pending agent's Noise msg1 (base64) into the slot
// (design.md §4.5). A missing/expired slot returns ErrPairNotFound.
func (s *Store) SetPairHS(ctx context.Context, pairHash, msg1 string) error {
	_, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: PairPK(pairHash)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET hs_msg1 = :m"),
		ConditionExpression: aws.String("attribute_exists(pk) AND exp > :now"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":m":   &types.AttributeValueMemberS{Value: msg1},
			":now": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", s.now().Unix())},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return ErrPairNotFound
	}
	if err != nil {
		return fmt.Errorf("store: set pair hs: %w", err)
	}
	return nil
}

// DeletePair removes the slot after a successful match, making the code
// one-shot.
func (s *Store) DeletePair(ctx context.Context, pairHash string) error {
	_, err := s.db.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: PairPK(pairHash)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
	})
	if err != nil {
		return fmt.Errorf("store: delete pair: %w", err)
	}
	return nil
}
