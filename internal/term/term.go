// Package term provides the agent's console writers. On Windows the writes
// are CRLF-explicit: PowerShell 5.1 children enable VT processing on the
// inherited console and never restore it, and under VT a bare \n is a line
// feed without carriage return, which staircases every later line.
package term

import (
	"fmt"
	"io"
	"os"
)

var (
	Out io.Writer = newWriter(os.Stdout)
	Err io.Writer = newWriter(os.Stderr)
)

// NewWriter wraps w with the platform's console-safe line endings.
func NewWriter(w io.Writer) io.Writer { return newWriter(w) }

func Println(a ...any)          { fmt.Fprintln(Out, a...) }
func Printf(f string, a ...any) { fmt.Fprintf(Out, f, a...) }
func Errln(a ...any)            { fmt.Fprintln(Err, a...) }
