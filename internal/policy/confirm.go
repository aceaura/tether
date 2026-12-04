package policy

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/aceaura/tether/internal/proto"
)

// confirmPolicy asks the remote holder for every command: it prints the full
// command and the originating client on the tty and waits for y/n. Anything
// other than y — another key, a read error, or silence past ConfirmTimeout —
// is a rejection (requirement 7.4).
type confirmPolicy struct {
	out io.Writer
	tty TTY
}

func (p *confirmPolicy) Mode() Mode { return ModeConfirm }

func (p *confirmPolicy) Check(ctx context.Context, c proto.Command) Decision {
	return p.ask(ctx, fmt.Sprintf("client=%s cmd=%s", c.Client, c.Cmd))
}

// ask prints summary on the tty and waits for y/n; shared by Check and CheckOp.
func (p *confirmPolicy) ask(ctx context.Context, summary string) Decision {
	prompt := fmt.Sprintf("[tether] %s\nallow? [y/N] ", summary)
	if _, err := p.tty.Write([]byte(prompt)); err != nil {
		return Decision{Allow: false, Reason: fmt.Sprintf("cannot write confirm prompt to tty: %v", err)}
	}
	if p.out != nil {
		_, _ = io.WriteString(p.out, prompt)
	}

	// The effective deadline is the earlier of the caller's ctx deadline and
	// ConfirmTimeout; tests drive the timeout with a short-lived ctx.
	cctx, cancel := context.WithTimeout(ctx, ConfirmTimeout)
	defer cancel()

	r, err := p.tty.ReadKey(cctx)
	// End the prompt line: without this every later log line continues from
	// the cursor left after "allow? [y/N] ", cascading across the terminal.
	_, _ = p.tty.Write([]byte("\r\n"))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return Decision{Allow: false, Reason: fmt.Sprintf("confirmation timed out after %s", ConfirmTimeout)}
		}
		return Decision{Allow: false, Reason: fmt.Sprintf("confirmation aborted: %v", err)}
	}
	if r == 'y' || r == 'Y' {
		return Decision{Allow: true}
	}
	return Decision{Allow: false, Reason: fmt.Sprintf("rejected by remote holder (key %q)", r)}
}
