package main

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi"

	"github.com/aceaura/tether/internal/wire"
)

// ConnectionPoster is the delivery abstraction over PostToConnection.
// *Poster is the production implementation; tests inject a mock. Caller
// holds this interface (rather than the concrete *Poster of the §8.4
// sketch) so the poster can be mocked per the task-9 test contract.
type ConnectionPoster interface {
	Post(ctx context.Context, connID string, f wire.Frame) error
	PostErr(ctx context.Context, connID, code, msg string) error
	Close(ctx context.Context, connID string) error
}

// Poster delivers frames via the API Gateway @connections endpoint.
type Poster struct {
	api *apigatewaymanagementapi.Client
}

// NewPoster builds the client from the event's domainName/stage:
// BaseEndpoint = https://<domain>/<stage>.
func NewPoster(cfg aws.Config, domain, stage string) *Poster {
	endpoint := "https://" + domain + "/" + stage
	return &Poster{
		api: apigatewaymanagementapi.NewFromConfig(cfg, func(o *apigatewaymanagementapi.Options) {
			o.BaseEndpoint = aws.String(endpoint)
		}),
	}
}

// Post delivers one frame. GoneException is propagated verbatim so the
// caller can decide to stash the frame in the OUTBOX.
func (p *Poster) Post(ctx context.Context, connID string, f wire.Frame) error {
	b, err := wire.Encode(f)
	if err != nil {
		return fmt.Errorf("handler: encode frame: %w", err)
	}
	_, err = p.api.PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{
		ConnectionId: aws.String(connID),
		Data:         b,
	})
	return err
}

// PostErr delivers an err frame — the single error return path.
func (p *Poster) PostErr(ctx context.Context, connID, code, msg string) error {
	return p.Post(ctx, connID, wire.Frame{T: wire.TypeErr, Code: code, Msg: msg})
}

// Close forcibly disconnects a connection (protocol violations).
func (p *Poster) Close(ctx context.Context, connID string) error {
	_, err := p.api.DeleteConnection(ctx, &apigatewaymanagementapi.DeleteConnectionInput{
		ConnectionId: aws.String(connID),
	})
	return err
}
