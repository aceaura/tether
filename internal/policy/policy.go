// Package policy implements the three execution policies of the tether agent:
// readonly (allowlist), confirm (per-command key press on the remote tty) and
// auto (dangerous-command blacklist only). See design.md §7, requirement 7.
package policy

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/aceaura/tether/internal/proto"
)

// ConfirmTimeout is the upper bound for waiting on a y/n key press in confirm
// mode (constant contract: agent.ConfirmTimeout = 60s). No input within this
// window is treated as a rejection (requirement 7.4).
const ConfirmTimeout = 60 * time.Second

// Mode is the execution policy selected by the agent's -policy flag.
type Mode string

const (
	ModeReadonly Mode = "readonly"
	ModeConfirm  Mode = "confirm"
	ModeAuto     Mode = "auto"
)

// Decision is the outcome of a policy check. When Allow is false, Reason is
// carried back to the client as Result.Rejected.
type Decision struct {
	Allow  bool
	Reason string
}

// Policy decides whether a command may run on this host.
type Policy interface {
	Mode() Mode
	Check(ctx context.Context, c proto.Command) Decision
	CheckOp(ctx context.Context, op Op) Decision
}

// ParseMode parses a -policy flag value; an invalid value is an error that
// lists the three legal values.
func ParseMode(s string) (Mode, error) {
	switch Mode(s) {
	case ModeReadonly, ModeConfirm, ModeAuto:
		return Mode(s), nil
	default:
		return "", fmt.Errorf("invalid policy mode %q (valid modes: readonly, confirm, auto)", s)
	}
}

// New builds the policy for mode m. out receives a copy of confirm prompts
// (may be nil). In ModeConfirm a usable tty is mandatory: a nil tty is an
// error, never a silent downgrade to auto (requirement 7.7).
func New(m Mode, out io.Writer, tty TTY) (Policy, error) {
	switch m {
	case ModeReadonly:
		return &readonlyPolicy{}, nil
	case ModeAuto:
		return &autoPolicy{}, nil
	case ModeConfirm:
		if tty == nil {
			return nil, fmt.Errorf("confirm mode requires an interactive tty; refusing to fall back to auto")
		}
		return &confirmPolicy{out: out, tty: tty}, nil
	default:
		return nil, fmt.Errorf("invalid policy mode %q (valid modes: readonly, confirm, auto)", m)
	}
}
