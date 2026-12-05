package policy

import (
	"bufio"
	"context"
	"io"
	"sync"
)

// stdioTTY serves confirm mode to GUI hosts that spawn the agent with pipes:
// prompts go to out (stdout) and keys arrive as lines on in (stdin). Unlike
// consoleTTY it reads whole lines and takes the first rune, so a host writing
// "y\n" cannot leave a stray newline queued for the next prompt.
type stdioTTY struct {
	in   io.Reader
	out  io.Writer
	keys chan keyResult
	done chan struct{}
	once sync.Once
}

// NewStdioTTY builds a TTY over the given streams. Closing it unblocks the
// reader goroutine; the underlying streams are owned by the caller.
func NewStdioTTY(in io.Reader, out io.Writer) TTY {
	t := &stdioTTY{
		in:   in,
		out:  out,
		keys: make(chan keyResult),
		done: make(chan struct{}),
	}
	go func() {
		br := bufio.NewReader(in)
		for {
			line, err := br.ReadString('\n')
			var r rune
			if len(line) > 0 {
				for _, c := range line {
					if c != '\r' && c != '\n' {
						r = c
						break
					}
				}
			}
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

func (t *stdioTTY) ReadKey(ctx context.Context) (rune, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-t.done:
		return 0, io.EOF
	case k := <-t.keys:
		return k.r, k.err
	}
}

func (t *stdioTTY) Write(p []byte) (int, error) { return t.out.Write(p) }

func (t *stdioTTY) Close() error {
	t.once.Do(func() { close(t.done) })
	return nil
}
