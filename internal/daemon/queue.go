package daemon

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	MaxQueueDepth    = 16
	ResultWaitBuffer = 45 * time.Second
	StaleAfter       = 3 * time.Minute
)

var (
	ErrBusy      = errors.New("busy: session already executing a command")
	ErrQueueFull = errors.New("queue_full: session command queue is full")
)

// Queue serializes commands per session: one executing, the rest FIFO-waiting.
// Depth counts commands holding or waiting for the execution slot.
type Queue struct {
	mu      sync.Mutex
	depth   int
	max     int
	waiters []chan struct{}
}

func NewQueue(depth int) *Queue {
	return &Queue{max: depth}
}

// Acquire takes the execution slot. noWait fails immediately with ErrBusy when
// the slot is taken; a full queue fails with ErrQueueFull. The caller's ctx
// bounds the wait (command timeout + ResultWaitBuffer).
func (q *Queue) Acquire(ctx context.Context, noWait bool) (func(), error) {
	q.mu.Lock()
	if q.depth == 0 {
		q.depth++
		q.mu.Unlock()
		return q.release, nil
	}
	if noWait {
		q.mu.Unlock()
		return nil, ErrBusy
	}
	if q.depth >= q.max {
		q.mu.Unlock()
		return nil, ErrQueueFull
	}
	ch := make(chan struct{})
	q.waiters = append(q.waiters, ch)
	q.depth++
	q.mu.Unlock()

	select {
	case <-ch:
		return q.release, nil
	case <-ctx.Done():
		q.mu.Lock()
		removed := false
		for i, w := range q.waiters {
			if w == ch {
				q.waiters = append(q.waiters[:i], q.waiters[i+1:]...)
				removed = true
				break
			}
		}
		if removed {
			q.depth--
			q.mu.Unlock()
			return nil, ctx.Err()
		}
		q.mu.Unlock()
		// release already handed us the slot (ch closed under the same mutex);
		// pass it on instead of leaking it.
		<-ch
		q.release()
		return nil, ctx.Err()
	}
}

func (q *Queue) release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.depth--
	if len(q.waiters) > 0 {
		ch := q.waiters[0]
		q.waiters = q.waiters[1:]
		close(ch)
	}
}

func (q *Queue) Depth() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.depth
}
