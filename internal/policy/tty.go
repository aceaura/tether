package policy

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"sync"
)

// TTY is the interactive terminal used by confirm mode. It must be the
// controlling terminal (/dev/tty or CONIN$), never os.Stdin: the agent may be
// started under nohup or with redirected stdin, where reading stdin would EOF
// instantly and reject every command (design.md §7.3).
type TTY interface {
	ReadKey(ctx context.Context) (rune, error)
	Write(p []byte) (int, error)
	Close() error
}

// consoleTTY adapts OS terminal files to TTY. A single background reader
// goroutine decodes runes so ReadKey can honor ctx cancellation even though
// file reads themselves are blocking; Close unblocks the reader.
type consoleTTY struct {
	in   *os.File
	out  *os.File
	keys chan keyResult
	done chan struct{}
	once sync.Once
}

type keyResult struct {
	r   rune
	err error
}

func newConsoleTTY(in, out *os.File) *consoleTTY {
	t := &consoleTTY{
		in:   in,
		out:  out,
		keys: make(chan keyResult),
		done: make(chan struct{}),
	}
	go func() {
		br := bufio.NewReader(in)
		for {
			r, _, err := br.ReadRune()
			select {
			case t.keys <- keyResult{r, err}:
			case <-t.done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return t
}

func (t *consoleTTY) ReadKey(ctx context.Context) (rune, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case k := <-t.keys:
		return k.r, k.err
	}
}

func (t *consoleTTY) Write(p []byte) (int, error) { return t.out.Write(p) }

func (t *consoleTTY) Close() error {
	var err error
	t.once.Do(func() {
		close(t.done)
		err = t.in.Close()
		if t.out != t.in {
			_ = t.out.Close()
		}
	})
	return err
}

// fakeTTY is the test double behind NewFakeTTY: it replays preset keys in
// order and records everything written to it.
type fakeTTY struct {
	mu   sync.Mutex
	keys []rune
	pos  int
	out  bytes.Buffer
}

// NewFakeTTY returns a TTY that yields the given keys one by one. Once the
// keys are exhausted ReadKey blocks until ctx is cancelled, so timeout tests
// run without feeding any key.
func NewFakeTTY(keys string) TTY {
	return &fakeTTY{keys: []rune(keys)}
}

func (f *fakeTTY) ReadKey(ctx context.Context) (rune, error) {
	f.mu.Lock()
	if f.pos < len(f.keys) {
		r := f.keys[f.pos]
		f.pos++
		f.mu.Unlock()
		return r, nil
	}
	f.mu.Unlock()
	<-ctx.Done()
	return 0, ctx.Err()
}

func (f *fakeTTY) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.Write(p)
}

func (f *fakeTTY) Close() error { return nil }

// output returns everything written to the fake tty so far.
func (f *fakeTTY) output() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.String()
}

var _ io.Writer = (*fakeTTY)(nil)
