package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/aceaura/tether/internal/crypto"
	"github.com/aceaura/tether/internal/daemon"
)

func runConnect(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	name := fs.String("name", "", "local alias for the session")
	relay := fs.String("relay", "", "relay URL or tether1 token (overrides config)")
	if helpRequested(fs, args) {
		return ExitOK
	}
	// Spec syntax puts <code> before the flags (design §11); Go's flag
	// package stops parsing at the first positional, so hoist it out first.
	rawCode, flagArgs, extra := hoistConnectCode(args)
	if err := fs.Parse(flagArgs); err != nil {
		return flagParseExit(err)
	}
	if rawCode == "" || extra || len(fs.Args()) != 0 {
		fmt.Fprintln(os.Stderr, "usage: tether-control connect <code> [--name N] [--relay URL]")
		return ExitUsage
	}
	code, err := crypto.NormalizePairCode(rawCode)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return ExitUsage
	}
	c, ec := ensureClient(ctx)
	if ec != ExitOK {
		return ec
	}
	defer c.Close()

	params := map[string]string{"code": code, "name": *name, "relay": *relay}
	var info daemon.SessionInfo
	callCtx, cancel := context.WithTimeout(ctx, daemon.StartupTimeout+daemon.RPCTimeout)
	defer cancel()
	if err := c.Call(callCtx, "connect", params, &info); err != nil {
		fmt.Fprintln(os.Stderr, "tether-control:", err)
		return exitCodeForError(err)
	}
	fmt.Printf("connected: %s (sid %s)\n", info.Name, info.SID)
	fmt.Printf("  os/arch: %s/%s  mode: %s  state: %s\n", info.OS, info.Arch, info.Mode, info.State)
	if info.ShellRecommended != "" {
		fmt.Printf("  recommended shell: %s (default %s)\n", info.ShellRecommended, info.ShellDefault)
	}
	fmt.Println("  next: tether-control info --shells --target", info.Name)
	return ExitOK
}

// hoistConnectCode separates the positional pair code from flag arguments so
// both `connect CODE --name N` and `connect --name N CODE` parse. extra reports
// a second positional (usage error).
func hoistConnectCode(args []string) (code string, flagArgs []string, extra bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
			if (a == "-name" || a == "--name" || a == "-relay" || a == "--relay") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else if code == "" {
			code = a
		} else {
			extra = true
		}
	}
	return code, flagArgs, extra
}
