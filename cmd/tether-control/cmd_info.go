package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/daemon"
	"github.com/aceaura/tether/internal/shelldoc"
)

// infoManifest is the info RPC result: the agent capabilities manifest plus
// the controller-side session flags. The caps fields stay flattened so
// `info --json` remains a superset of the manifest (multi-session-desktop
// requirement 3.7/5.2/5.3).
type infoManifest struct {
	caps.Capabilities
	Invalid       bool   `json:"invalid"`
	InvalidReason string `json:"invalid_reason,omitempty"`
}

func runInfo(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	target := fs.String("target", "", "session alias or sid handle")
	asJSON := fs.Bool("json", false, "emit JSON")
	shells := fs.Bool("shells", false, "only the shell table and dialect hints")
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

	t, ec := resolveTarget(ctx, c, *target)
	if ec != ExitOK {
		return ec
	}
	var manifest infoManifest
	callCtx, cancel := context.WithTimeout(ctx, daemon.RPCTimeout)
	defer cancel()
	if err := c.Call(callCtx, "info", map[string]string{"target": t}, &manifest); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	switch {
	case *shells:
		fmt.Print(FormatCapsShellTable(manifest.Capabilities))
		fmt.Print(shelldoc.Render(manifest.Shells))
	case *asJSON:
		b, _ := json.MarshalIndent(manifest, "", "  ")
		fmt.Println(string(b))
	default:
		fmt.Print(FormatCaps(manifest.Capabilities))
		if manifest.Invalid {
			fmt.Printf("invalid:   %s — re-pair required\n", manifest.InvalidReason)
		}
	}
	return ExitOK
}
