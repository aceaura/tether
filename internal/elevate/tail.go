package elevate

import (
	"bytes"
	"os"
	"strings"
)

// tail reads a growing file as lines. The elevated agent cannot hand its output
// back through a pipe, so the wrapper redirects stdout+stderr into a file that
// this reads incrementally. Bytes are only decoded up to the last newline, so a
// multi-byte character split across two reads is not mangled.
type tail struct {
	path    string
	pos     int
	pending []byte
}

// pump returns the lines completed since the previous call.
func (t *tail) pump() []string {
	f, err := os.Open(t.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	size := int(st.Size())
	if size < t.pos {
		// The wrapper truncates the file when it opens the redirect.
		t.pos = 0
		t.pending = t.pending[:0]
	}
	if size == t.pos {
		return nil
	}
	buf := make([]byte, size-t.pos)
	n, err := f.ReadAt(buf, int64(t.pos))
	if n == 0 {
		return nil
	}
	_ = err // a short read is fine; the next pump picks up the rest
	t.pos += n
	t.pending = append(t.pending, buf[:n]...)
	nl := bytes.LastIndexByte(t.pending, '\n')
	if nl < 0 {
		return nil
	}
	text := string(t.pending[:nl+1])
	t.pending = append([]byte(nil), t.pending[nl+1:]...)
	var out []string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		out = append(out, strings.TrimSuffix(line, "\r"))
	}
	return out
}
