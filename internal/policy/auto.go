package policy

import (
	"context"

	"github.com/aceaura/tether/internal/proto"
)

// autoPolicy executes automatically but still rejects commands on the
// dangerous blacklist (proto.CheckDangerous, requirement 7.3). The blacklist
// is a safety net against slips, not a security boundary.
type autoPolicy struct{}

func (p *autoPolicy) Mode() Mode { return ModeAuto }

func (p *autoPolicy) Check(_ context.Context, c proto.Command) Decision {
	if err := proto.CheckDangerous(c.Cmd); err != nil {
		return Decision{Allow: false, Reason: err.Error()}
	}
	return Decision{Allow: true}
}
