package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/aceaura/tether/internal/daemon"
)

func runLs(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emit JSON")
	if helpRequested(fs, args) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	c, ec := ensureClient(ctx)
	if ec != ExitOK {
		return ec
	}
	defer c.Close()

	var out struct {
		Sessions []daemon.SessionInfo `json:"sessions"`
	}
	callCtx, cancel := context.WithTimeout(ctx, daemon.RPCTimeout)
	defer cancel()
	if err := c.Call(callCtx, "ls", nil, &out); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(out.Sessions, "", "  ")
		fmt.Println(string(b))
		return ExitOK
	}
	if len(out.Sessions) == 0 {
		fmt.Println("no sessions — run: tether-control connect <code>")
		return ExitOK
	}
	fmt.Print(FormatSessions(out.Sessions))
	return ExitOK
}
