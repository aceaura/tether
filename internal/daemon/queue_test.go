package daemon

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestQueueSerializes(t *testing.T) {
	q := NewQueue(MaxQueueDepth)
	var running, maxRunning atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := q.Acquire(context.Background(), false)
			if err != nil {
				t.Error(err)
				return
			}
			cur := running.Add(1)
			for {
				old := maxRunning.Load()
				if cur <= old || maxRunning.CompareAndSwap(old, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			running.Add(-1)
			rel()
		}()
	}
	wg.Wait()
	if maxRunning.Load() != 1 {
		t.Fatalf("max concurrency = %d, want 1", maxRunning.Load())
	}
	if q.Depth() != 0 {
		t.Fatalf("depth after drain = %d", q.Depth())
	}
}

func TestQueueNoWaitBusy(t *testing.T) {
	q := NewQueue(MaxQueueDepth)
	rel, err := q.Acquire(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	if _, err := q.Acquire(context.Background(), true); err != ErrBusy {
		t.Fatalf("got %v, want ErrBusy", err)
	}
}

func TestQueueFull(t *testing.T) {
	q := NewQueue(MaxQueueDepth)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rel, err := q.Acquire(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 1; i < MaxQueueDepth; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := q.Acquire(ctx, false)
			if err != nil {
				t.Error(err)
				return
			}
			r()
		}()
		for q.Depth() < i+1 {
			time.Sleep(time.Millisecond)
		}
	}
	if _, err := q.Acquire(ctx, false); err != ErrQueueFull {
		t.Fatalf("17th acquire: got %v, want ErrQueueFull", err)
	}
	rel()
	wg.Wait()
	if q.Depth() != 0 {
		t.Fatalf("depth after drain = %d", q.Depth())
	}
}

func TestQueueWaitCtxCancel(t *testing.T) {
	q := NewQueue(MaxQueueDepth)
	rel, err := q.Acquire(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := q.Acquire(ctx, false); err == nil {
		t.Fatal("expected ctx error")
	}
	rel()
	if q.Depth() != 0 {
		t.Fatalf("depth = %d after cancel+release, want 0", q.Depth())
	}
	rel2, err := q.Acquire(context.Background(), true)
	if err != nil {
		t.Fatalf("slot leaked after cancelled waiter: %v", err)
	}
	rel2()
}
