package policy

import "context"

// Op is a non-shell operation (input injection or screen capture) presented to
// the policy. Summary is the human-readable description shown on the confirm
// tty; for input it must be the privacy-redacted audit form unless the holder
// is being asked (design D6).
type Op struct {
	Kind    string // "input" | "screen"
	Summary string
}

func (p *readonlyPolicy) CheckOp(_ context.Context, op Op) Decision {
	if op.Kind == "input" {
		return Decision{Allow: false, Reason: "policy_readonly"}
	}
	return Decision{Allow: true}
}

func (p *autoPolicy) CheckOp(_ context.Context, _ Op) Decision {
	return Decision{Allow: true}
}

func (p *confirmPolicy) CheckOp(ctx context.Context, op Op) Decision {
	return p.ask(ctx, op.Summary)
}
