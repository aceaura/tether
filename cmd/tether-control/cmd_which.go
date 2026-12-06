package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"text/tabwriter"
)

// whichBinaries is the fixed set of binaries `tether-control which` reports
// (multi-session-desktop requirement 8.1).
var whichBinaries = []string{"tether-control", "tether-control-daemon", "tether-agent"}

// whichOrder documents the resolution order shared by the three binaries.
var whichOrder = []string{"env", "path", "install", "assets"}

// Sources reported for each binary. "missing" means no candidate existed.
const (
	sourceEnv     = "env"
	sourcePath    = "path"
	sourceInstall = "install"
	sourceAssets  = "assets"
	sourceMissing = "missing"
)

// installDirsFn / assetDirsFn are seams so the resolution order can be tested
// without touching the real install directories.
var (
	installDirsFn = platformInstallDirs
	assetDirsFn   = platformAssetDirs
)

// binaryLoc is one resolved binary: absolute path plus where it came from.
type binaryLoc struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Source string `json:"source"`
	Found  bool   `json:"found"`
}

// runWhich implements `tether-control which [--json]` (requirement 8.1/8.5).
// It never fails on a missing binary: a harness needs the report itself, and a
// missing entry is data (`found:false`, `source:"missing"`), not an error.
// Exit code is 0 unless the flags do not parse.
func runWhich(_ context.Context, args []string) int {
	fs := flag.NewFlagSet("which", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emit JSON")
	if helpRequested(fs, args) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if len(fs.Args()) != 0 {
		fmt.Fprintln(os.Stderr, "usage: tether-control which [--json]")
		return ExitUsage
	}
	locs := resolveBinaries()
	if *asJSON {
		printJSON(map[string]any{"order": whichOrder, "binaries": locs})
		return ExitOK
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSOURCE\tPATH")
	for _, l := range locs {
		path := l.Path
		if !l.Found {
			path = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", l.Name, l.Source, path)
	}
	_ = tw.Flush()
	fmt.Println("order: env > path > install > assets (TETHER_CLI_BIN / TETHER_AGENT_BIN, PATH, install dir, desktop assets)")
	return ExitOK
}

// resolveBinaries resolves all three binaries in whichBinaries order.
func resolveBinaries() []binaryLoc {
	cliEnv := os.Getenv("TETHER_CLI_BIN")
	agentEnv := os.Getenv("TETHER_AGENT_BIN")
	out := make([]binaryLoc, 0, len(whichBinaries))
	for _, name := range whichBinaries {
		out = append(out, resolveBinary(name, cliEnv, agentEnv))
	}
	return out
}

// resolveBinary walks the fixed order for one binary:
//
//  1. env     — TETHER_CLI_BIN for tether-control, TETHER_AGENT_BIN for
//     tether-agent; tether-control-daemon has no env of its own, so it is
//     looked up next to TETHER_CLI_BIN (internal/daemon/launch.go requires
//     the daemon to sit in the CLI's own directory).
//  2. path    — the first absolute PATH entry holding the file (cwd is never
//     consulted, so a stray binary next to the caller cannot mask PATH).
//  3. install — the platform install directories of the desktop package.
//  4. assets  — the desktop app's bundled assets next to the running
//     executable (mirrors client/lib/services/agent_binary.dart).
func resolveBinary(name, cliEnv, agentEnv string) binaryLoc {
	file := binaryFileName(name)

	switch name {
	case "tether-control":
		if p, ok := absExisting(cliEnv); ok {
			return foundLoc(name, p, sourceEnv)
		}
	case "tether-agent":
		if p, ok := absExisting(agentEnv); ok {
			return foundLoc(name, p, sourceEnv)
		}
	case "tether-control-daemon":
		if cliEnv != "" {
			if p, ok := absExisting(filepath.Join(filepath.Dir(cliEnv), file)); ok {
				return foundLoc(name, p, sourceEnv)
			}
		}
	}

	if p, ok := lookPath(file); ok {
		if ap, ok := absExisting(p); ok {
			return foundLoc(name, ap, sourcePath)
		}
	}
	for _, dir := range installDirsFn() {
		if p, ok := absExisting(filepath.Join(dir, file)); ok {
			return foundLoc(name, p, sourceInstall)
		}
	}
	for _, dir := range assetDirsFn() {
		if p, ok := absExisting(filepath.Join(dir, file)); ok {
			return foundLoc(name, p, sourceAssets)
		}
	}
	return binaryLoc{Name: name, Source: sourceMissing}
}

// lookPath scans PATH for file without consulting the current directory:
// exec.LookPath prefers the cwd on Windows and then fails with exec.ErrDot, so
// a stray binary next to the caller would silently mask a valid PATH entry and
// drop the report to install/assets.
func lookPath(file string) (string, bool) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, file)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, true
		}
	}
	return "", false
}

func foundLoc(name, path, source string) binaryLoc {
	return binaryLoc{Name: name, Path: path, Source: source, Found: true}
}

// binaryFileName appends the Windows extension.
func binaryFileName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// absExisting returns the absolute path of p when it is an existing file.
func absExisting(p string) (string, bool) {
	if p == "" {
		return "", false
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		return "", false
	}
	return abs, true
}

// platformInstallDirs lists the fixed install directories of the desktop
// package (multi-session-desktop requirement 7.1/7.2/7.3).
func platformInstallDirs() []string {
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			return nil
		}
		return []string{filepath.Join(base, "Programs", "Tether Desktop", "bin")}
	case "darwin":
		dirs := []string{"/Applications/Tether Desktop.app/Contents/Resources/bin"}
		if home, err := os.UserHomeDir(); err == nil {
			dirs = append(dirs, filepath.Join(home, "Applications", "Tether Desktop.app", "Contents", "Resources", "bin"))
		}
		return dirs
	default:
		return []string{"/opt/tether-desktop/bin", "/usr/lib/tether-desktop/bin"}
	}
}

// platformAssetDirs mirrors client/lib/services/agent_binary.dart: the
// packaged desktop keeps the three binaries under
// <exe dir>/data/flutter_assets/assets/bin/<platform>/, and a flat `bin/` next
// to the executable covers the plain install layout (requirement 7.4).
func platformAssetDirs() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	base := filepath.Dir(exe)
	return []string{
		filepath.Join(base, "data", "flutter_assets", "assets", "bin", assetPlatformDir()),
		filepath.Join(base, "assets", "bin", assetPlatformDir()),
		filepath.Join(base, "bin"),
	}
}

// assetPlatformDir is the directory name the desktop packager uses; note it
// is "macos", not runtime.GOOS's "darwin".
func assetPlatformDir() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

// binarySourceSummary renders the doctor detail line for the binary sources.
func binarySourceSummary(locs []binaryLoc) (bool, string) {
	byName := make(map[string]binaryLoc, len(locs))
	for _, l := range locs {
		byName[l.Name] = l
	}
	detail := ""
	for _, l := range locs {
		if detail != "" {
			detail += "; "
		}
		if l.Found {
			detail += fmt.Sprintf("%s=%s (%s)", l.Name, l.Source, l.Path)
		} else {
			detail += fmt.Sprintf("%s=missing", l.Name)
		}
	}
	// tether-agent normally runs on the remote host, so only the local pair
	// decides the check; the agent entry is still reported.
	ctl, ctlOK := byName["tether-control"]
	daemon, daemonOK := byName["tether-control-daemon"]
	ok := ctlOK && ctl.Found && daemonOK && daemon.Found
	if ok && filepath.Dir(ctl.Path) != filepath.Dir(daemon.Path) {
		detail += "; note: tether-control-daemon must sit next to tether-control (internal/daemon/launch.go)"
	}
	return ok, detail
}
