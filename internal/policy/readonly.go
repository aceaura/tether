package policy

import (
	"context"

	"github.com/aceaura/tether/internal/proto"
)

// readonlyPolicy allows only the read-only allowlist enforced by
// proto.CheckReadOnly (requirement 7.2).
type readonlyPolicy struct{}

func (p *readonlyPolicy) Mode() Mode { return ModeReadonly }

func (p *readonlyPolicy) Check(_ context.Context, c proto.Command) Decision {
	if err := proto.CheckReadOnly(c.Cmd); err != nil {
		return Decision{Allow: false, Reason: err.Error()}
	}
	return Decision{Allow: true}
}
