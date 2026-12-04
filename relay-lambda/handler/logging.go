package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// logOut is the log sink (stdout in Lambda); tests swap it to capture output.
var logOut io.Writer = os.Stdout

// logLevel mirrors the LOG_LEVEL env var ("info" or "debug").
var logLevel = "info"

// logAllowed is the field whitelist — an assertion-style guard enforcing
// requirement 8.10: frame Body (and tickets / pair hashes / keys) must never
// reach CloudWatch. Anything not listed here is dropped, including "b",
// "body", "tk", "ph", "pk".
var logAllowed = map[string]bool{
	"route":      true,
	"sid":        true,
	"conn":       true,
	"action":     true,
	"result":     true,
	"latency_ms": true,
	"mid":        true,
	"seq":        true,
	"size":       true,
	"code":       true,
	"role":       true,
}

// logJSON emits one single-line JSON structured log record (requirement
// 12.4). Fields outside the whitelist are silently dropped so a caller
// mistake can never leak a frame body.
func logJSON(fields map[string]any) {
	safe := make(map[string]any, len(fields))
	for k, v := range fields {
		if logAllowed[k] {
			safe[k] = v
		}
	}
	b, err := json.Marshal(safe)
	if err != nil {
		return
	}
	fmt.Fprintln(logOut, string(b))
}
