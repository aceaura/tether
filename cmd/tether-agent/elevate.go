package main

import (
	"os"
	"path/filepath"
	"time"

	"github.com/aceaura/tether/internal/caps"
	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/elevate"
	"github.com/aceaura/tether/internal/term"
)

// elevatedEnvKeys are handed to the wrapper explicitly: elevation starts a
// fresh process tree, so proxies and TETHER_HOME are not inherited.
var elevatedEnvKeys = []string{
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY",
	"https_proxy", "http_proxy", "no_proxy",
	"TETHER_HOME",
}

// elevatedArgs builds the flags of the elevated agent: same relay/mode/ttl/
// idle/pair-ttl, label suffixed with -admin, and policy forced to auto because
// the elevated process has no stdin pipe to answer a confirm prompt. -elevate
// is never forwarded, so the child cannot recurse.
func elevatedArgs(fl agentFlags, base string) []string {
	return []string{
		"-relay", fl.relay,
		"-mode", fl.mode,
		"-policy", "auto",
		"-ttl", fl.ttl.String(),
		"-idle", fl.idle.String(),
		"-pair-ttl", fl.pairTTL.String(),
		"-name", base + "-admin",
	}
}

// startElevated launches a second agent behind the OS elevation prompt and
// mirrors its output as "[admin] …" lines. It returns a stop function that asks
// the OS to terminate the elevated agent (a second authorization prompt).
func startElevated(fl agentFlags) func() {
	if caps.IsElevated() {
		term.Println("elevate: this process already runs as administrator/root; no second session needed")
		return func() {}
	}
	exe, err := os.Executable()
	if err != nil {
		term.Errln("elevate:", err)
		return func() {}
	}
	base := fl.name
	if base == "" {
		base, _ = os.Hostname()
	}
	env := map[string]string{}
	for _, k := range elevatedEnvKeys {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	dir := filepath.Join(config.Home(), "elevated")
	term.Println("elevate: requesting OS authorization for a second agent named", base+"-admin",
		"(policy auto); confirm the system dialog")
	sess, err := elevate.Start(elevate.Options{
		Binary: exe,
		Args:   elevatedArgs(fl, base),
		Env:    env,
		Dir:    dir,
	})
	if err != nil {
		term.Errln("elevate:", err)
		return func() {}
	}
	go func() {
		for line := range sess.Lines() {
			term.Printf("[admin] %s\n", line)
		}
		if code := sess.ExitCode(); code != 0 {
			term.Printf("[admin] elevated session ended (exit code %d)\n", code)
		}
	}()
	return func() {
		sess.Stop()
		select {
		case <-sess.Done():
		case <-time.After(5 * time.Second):
			term.Printf("[admin] elevated session still running (pid %d); stopping it needs another authorization\n", sess.PID())
		}
	}
}
