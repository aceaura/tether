// Command tether-relay is the self-hosted single-process relay (v1 task 17,
// requirement 3.4). It speaks the exact same line protocol and matching
// semantics as the Lambda WS stack (design.md §3, §4.3, §8.2, §8.4), with
// in-memory state tables instead of DynamoDB. Clients tell the two apart by
// URL only.
//
// Like relay-lambda, this binary must never import internal/crypto: the relay
// only ever sees pair hashes, public keys, ticket hashes and ciphertext.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "listen address (ws:// unless -cert/-key given)")
	cert := flag.String("cert", "", "TLS certificate file; with -key serves wss://")
	key := flag.String("key", "", "TLS private key file; with -cert serves wss://")
	verbose := flag.Bool("v", false, "verbose per-frame JSON logging (never logs frame bodies)")
	lease := flag.Duration("lease", LeaseSec, "long-session lease; renewed by activity while the session is alive")
	detachedGrace := flag.Duration("detached-grace", DetachedGraceSec, "how long a long session survives after both sides detach")
	connectMax := flag.Int("connect-max-per-ip", ConnectMaxPerIP, "dial budget per IP per rate window (resume dials no longer consume the hello budget)")
	flag.Parse()

	if (*cert == "") != (*key == "") {
		fmt.Fprintln(os.Stderr, "tether-relay: -cert and -key must be provided together")
		os.Exit(2)
	}

	cfg := defaultConfig()
	cfg.leaseSec = *lease
	cfg.detachedGraceSec = *detachedGrace
	cfg.connectMaxPerIP = *connectMax
	r := newRelay(cfg, os.Stderr, *verbose)

	mux := http.NewServeMux()
	mux.HandleFunc("/", r.handleWS)
	srv := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		r.log(map[string]any{"route": "shutdown", "action": "signal", "result": "closing"})
		r.shutdown() // closes every tracked WebSocket connection
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	scheme := "ws"
	var err error
	if *cert != "" {
		scheme = "wss"
		err = srv.ListenAndServeTLS(*cert, *key)
	} else {
		err = srv.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "tether-relay: %v\n", err)
		os.Exit(1)
	}
	r.log(map[string]any{"route": "shutdown", "action": "exit", "result": "ok", "listen": *listen, "scheme": scheme})
}
