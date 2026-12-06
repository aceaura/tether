package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// SessionItem is the session record (design.md §8.2 row 2). Sid and TTLSec
// are inputs only; the stored attributes are exactly the §8.2 shape.
//
// Long marks a long-lived session (hello.long): its Exp is a renewable lease
// (now+LeaseSec, renewed on activity) instead of the fixed now+ttl+grace.
// Records written before this field existed decode as Long=false, i.e. they
// keep the short-lived semantics byte for byte.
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
	Long         bool   `dynamodbav:"long"`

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

// LeaseExpiry is the expiry a long-lived session is renewed to right now
// (now + LeaseSec). Callers pass it to RenewSession so the lease length has a
// single source of truth inside the store.
func (s *Store) LeaseExpiry() int64 {
	return s.now().Add(time.Duration(s.leaseSec()) * time.Second).Unix()
}

// RenewSession extends a long-lived session's lease to exp.
//
// The throttling lives in the ConditionExpression: the write only lands when
// the stored exp has already dropped below exp-LeaseSec/2, i.e. when less
// than half the lease is left (requirement 4.2). Because the stored exp only
// ever moves forward by this call, consecutive activity can therefore not
// write more often than once per LeaseSec/2 — comfortably above the
// LeaseSec/4 floor of requirement 4.6 — and a session that is already freshly
// leased costs a single failed conditional check instead of a write.
//
// A ConditionalCheckFailedException (fresh lease, or session already gone) is
// NOT an error: renewal is best effort and the caller must never fail a
// data/ping/resume because of it.
func (s *Store) RenewSession(ctx context.Context, sid string, exp int64) error {
	threshold := exp - s.leaseSec()/2
	_, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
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
		// Fresh enough already (or the record is gone): nothing to write.
		s.logf(map[string]any{"sid": sid, "action": "renew", "result": "throttled"})
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: renew session: %w", err)
	}
	s.logf(map[string]any{"sid": sid, "action": "renew", "result": "ok"})
	return nil
}

// RebindConn swaps the connection id and ticket hash for one role on resume.
// The update is conditioned on the OLD ticket hash matching, so a replayed
// ticket cannot rebind twice. oldTicketHash is an extra parameter beyond the
// §8.3 sketch precisely to enforce that condition atomically.
//
// A long-lived session is also re-leased here: a resume is activity, and a
// session whose exp was pressed down by MarkDetached must come back to a full
// lease. Short-lived sessions are left byte-for-byte unchanged.
func (s *Store) RebindConn(ctx context.Context, sid, role, connID, oldTicketHash, newTicketHash string) error {
	connAttr, tkAttr, detached, err := roleAttrs(role)
	if err != nil {
		return err
	}
	out, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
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
		ReturnValues: types.ReturnValueAllNew,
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
	// The rebind itself already committed; a decode hiccup must not turn a
	// successful resume into an error, so renewal is best effort.
	var si SessionItem
	if uerr := attributevalue.UnmarshalMap(out.Attributes, &si); uerr == nil && si.Long {
		if rerr := s.RenewSession(ctx, sid, s.LeaseExpiry()); rerr != nil {
			s.logf(map[string]any{"sid": sid, "role": role, "action": "renew_on_resume", "result": "error"})
		}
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
//
// For a long-lived session whose BOTH ends are now detached the record's exp
// is pressed down to now+DetachedGrace (requirement 4.3): an abandoned long
// session is reclaimed in 30m instead of lingering for a full lease. A
// session with one end still attached keeps its lease so the detached side
// can resume, and short-lived sessions are left byte-for-byte unchanged.
func (s *Store) MarkDetached(ctx context.Context, sid, role string) error {
	return s.markDetached(ctx, sid, role, "")
}

// MarkDetachedConn is MarkDetached restricted to the connection still bound to
// the role. A $disconnect for a connection the role has already resumed away
// from (or a retried event for an old connection) must not detach the live
// side.
func (s *Store) MarkDetachedConn(ctx context.Context, sid, role, connID string) error {
	return s.markDetached(ctx, sid, role, connID)
}

func (s *Store) markDetached(ctx context.Context, sid, role, connID string) error {
	connAttr, _, detached, err := roleAttrs(role)
	if err != nil {
		return err
	}
	cond := "attribute_exists(pk)"
	vals := map[string]types.AttributeValue{
		":empty":    &types.AttributeValueMemberS{Value: ""},
		":detached": &types.AttributeValueMemberS{Value: detached},
	}
	if connID != "" {
		cond += " AND #conn = :bound"
		vals[":bound"] = &types.AttributeValueMemberS{Value: connID}
	}
	out, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #conn = :empty, #state = :detached"),
		ConditionExpression: aws.String(cond),
		ExpressionAttributeNames: map[string]string{
			"#conn":  connAttr,
			"#state": "state",
		},
		ExpressionAttributeValues: vals,
		ReturnValues:              types.ReturnValueAllNew,
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: mark detached: %w", err)
	}
	// The detach itself already committed; pressing exp is a best-effort
	// follow-up and must never turn a clean $disconnect into an error.
	var si SessionItem
	if uerr := attributevalue.UnmarshalMap(out.Attributes, &si); uerr != nil || !si.Long {
		return nil
	}
	other := si.ClientConn
	if role == RoleClient {
		other = si.AgentConn
	}
	if other != "" {
		return nil // the peer is still attached: keep the lease for its resume
	}
	exp := s.now().Add(s.detachedGrace()).Unix()
	_, err = s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.table),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: SessPK(sid)},
			"sk": &types.AttributeValueMemberS{Value: skMeta},
		},
		UpdateExpression:    aws.String("SET #exp = :exp"),
		ConditionExpression: aws.String("attribute_exists(pk) AND #exp > :exp"),
		ExpressionAttributeNames: map[string]string{
			"#exp": "exp",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":exp": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", exp)},
		},
	})
	if errors.As(err, &ccf) {
		return nil // already shorter than the grace window (or gone)
	}
	if err != nil {
		return fmt.Errorf("store: press detached exp: %w", err)
	}
	s.logf(map[string]any{"sid": sid, "role": role, "action": "detached_expiry", "result": "ok"})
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
