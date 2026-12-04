package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// rlItem is the rate-limit counter (design.md §8.2 row 5).
type rlItem struct {
	PK       string `dynamodbav:"pk"`
	SK       string `dynamodbav:"sk"`
	Attempts int    `dynamodbav:"attempts"`
	Exp      int64  `dynamodbav:"exp"`
}

// Hit atomically increments the per-IP counter for kind (PAIR / HELLO) and
// returns ErrRateLimited when it exceeds max. The window is IPRateWindow,
// anchored at the first hit; an expired counter is reset atomically.
func (s *Store) Hit(ctx context.Context, ip, kind string, max int) error {
	now := s.now().Unix()
	exp := now + int64(IPRateWindow.Seconds())
	key := map[string]types.AttributeValue{
		"pk": &types.AttributeValueMemberS{Value: RLPK(ip)},
		"sk": &types.AttributeValueMemberS{Value: kind},
	}
	var ccf *types.ConditionalCheckFailedException
	for attempt := 0; attempt < 2; attempt++ {
		out, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName:           aws.String(s.table),
			Key:                 key,
			UpdateExpression:    aws.String("SET attempts = if_not_exists(attempts, :zero) + :one, exp = if_not_exists(exp, :exp)"),
			ConditionExpression: aws.String("attribute_not_exists(pk) OR exp > :now"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":zero": &types.AttributeValueMemberN{Value: "0"},
				":one":  &types.AttributeValueMemberN{Value: "1"},
				":exp":  &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", exp)},
				":now":  &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", now)},
			},
			ReturnValues: types.ReturnValueAllNew,
		})
		if err == nil {
			var it rlItem
			if uerr := attributevalue.UnmarshalMap(out.Attributes, &it); uerr != nil {
				return fmt.Errorf("store: unmarshal ratelimit: %w", uerr)
			}
			if it.Attempts > max {
				return ErrRateLimited
			}
			return nil
		}
		if !errors.As(err, &ccf) {
			return fmt.Errorf("store: ratelimit hit: %w", err)
		}
		// The counter exists but its window expired: reset it, guarded so a
		// concurrent refresher wins and we retry the increment instead.
		item, merr := attributevalue.MarshalMap(rlItem{
			PK: RLPK(ip), SK: kind, Attempts: 1, Exp: exp,
		})
		if merr != nil {
			return fmt.Errorf("store: marshal ratelimit: %w", merr)
		}
		_, perr := s.db.PutItem(ctx, &dynamodb.PutItemInput{
			TableName:           aws.String(s.table),
			Item:                item,
			ConditionExpression: aws.String("attribute_not_exists(pk) OR exp <= :now"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":now": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", now)},
			},
		})
		if perr == nil {
			if 1 > max {
				return ErrRateLimited
			}
			return nil
		}
		if !errors.As(perr, &ccf) {
			return fmt.Errorf("store: ratelimit reset: %w", perr)
		}
		// Lost the reset race; loop once to increment the fresh counter.
	}
	return fmt.Errorf("store: ratelimit contention")
}
