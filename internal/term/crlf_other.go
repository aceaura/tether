//go:build !windows

package term

import "io"

func newWriter(w io.Writer) io.Writer { return w }
