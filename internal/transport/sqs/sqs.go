//go:build sqs

// Package sqs is the compatibility-only transport backend kept for existing
// qcs-bridge deployments (requirement 3.6). Its data plane still needs AWS
// credentials, so it is not the recommended path for tether; new deployments
// use wss. The long-term keep/drop decision is v2 task 24.
package sqs

import (
	"context"
	"errors"

	"github.com/aceaura/tether/internal/transport"
)

// New constructs the SQS backend. Existing qcs-bridge deployments keep using
// qcs-bridge itself; tether reserves this slot behind the sqs build tag so the
// default agent binary never links the AWS SDK (requirement 3.8).
func New(ctx context.Context, region, cmdQueue, resultQueue, heartbeatQueue, secret string) (transport.Transport, error) {
	return nil, errors.New("sqs backend is compatibility-only: existing deployments stay on qcs-bridge; use the wss backend (see v2 task 24)")
}
