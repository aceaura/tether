// Command bootstrap is the tether Lambda WS relay entry point (design.md
// §8.4). One binary serves $connect / $disconnect / $default via RouteKey.
package main

import (
	"context"
	"log"
	"os"
	"strconv"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"

	relay "github.com/aceaura/tether/relay-lambda/store"
)

// defaultSessionTTLSec mirrors agent.DefaultTTL (2h); the relay cannot
// import internal/agentcore (it pulls in crypto), so the value is mirrored.
const defaultSessionTTLSec = 7200

func main() {
	ctx := context.Background()
	table := os.Getenv("TABLE_NAME")
	if table == "" {
		log.Fatal("TABLE_NAME is required")
	}
	ttl := int64(defaultSessionTTLSec)
	if v := os.Getenv("SESSION_TTL_SEC"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			ttl = n
		}
	}
	if lvl := os.Getenv("LOG_LEVEL"); lvl != "" {
		logLevel = lvl
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatalf("load aws config: %v", err)
	}
	st := relay.New(cfg, table)
	st.Log = logJSON // whitelist-guarded; the store never passes frame content
	r := &Router{
		Store:         st,
		SessionTTLSec: ttl,
		Posters: func(domain, stage string) ConnectionPoster {
			return NewPoster(cfg, domain, stage)
		},
	}
	lambda.Start(r.Handle)
}
