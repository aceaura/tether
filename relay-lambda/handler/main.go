// Command bootstrap is the tether Lambda WS relay entry point (design.md
// §8.4). One binary serves $connect / $disconnect / $default via RouteKey.
package main

import (
	"context"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"

	relay "github.com/aceaura/tether/relay-lambda/store"
)

// defaultSessionTTLSec mirrors agent.DefaultTTL (2h); the relay cannot
// import internal/agentcore (it pulls in crypto), so the value is mirrored.
// It only governs SHORT-lived sessions: long sessions (hello.long) use the
// renewable lease instead.
const defaultSessionTTLSec = 7200

// envInt reads a positive integer from the environment, falling back to def.
func envInt(name string, def int64) int64 {
	if v := os.Getenv(name); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func main() {
	ctx := context.Background()
	table := os.Getenv("TABLE_NAME")
	if table == "" {
		log.Fatal("TABLE_NAME is required")
	}
	ttl := envInt("SESSION_TTL_SEC", defaultSessionTTLSec)
	lease := envInt("LEASE_SEC", int64(relay.LeaseSec))
	detached := envInt("DETACHED_GRACE_SEC", int64(relay.DetachedGrace.Seconds()))
	connectMax := envInt("CONNECT_MAX_PER_IP", int64(relay.ConnectMaxPerIP))
	if lvl := os.Getenv("LOG_LEVEL"); lvl != "" {
		logLevel = lvl
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatalf("load aws config: %v", err)
	}
	st := relay.New(cfg, table)
	st.Log = logJSON // whitelist-guarded; the store never passes frame content
	st.LeaseSec = lease
	st.DetachedGrace = time.Duration(detached) * time.Second
	r := &Router{
		Store:            st,
		SessionTTLSec:    ttl,
		LeaseSec:         lease,
		DetachedGraceSec: detached,
		ConnectMaxPerIP:  int(connectMax),
		Posters: func(domain, stage string) ConnectionPoster {
			return NewPoster(cfg, domain, stage)
		},
	}
	lambda.Start(r.Handle)
}
