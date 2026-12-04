//go:build windows

package term

import (
	"bytes"
	"io"
	"sync"
)

func newWriter(w io.Writer) io.Writer { return &crlfWriter{w: w} }

// crlfWriter emits \r\n for every line break regardless of the console mode
// (processed output, VT processing, or raw): explicit \r\n is correct in all
// three, while a bare \n staircases under VT and a bare \r overwrites in raw.
type crlfWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (c *crlfWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b bytes.Buffer
	b.Grow(len(p) + 16)
	for i, ch := range p {
		if ch == '\n' && (i == 0 || p[i-1] != '\r') {
			b.WriteByte('\r')
		}
		b.WriteByte(ch)
	}
	if _, err := c.w.Write(b.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}
