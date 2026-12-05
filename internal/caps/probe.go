package caps

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/screencap"
)

// versionLineMax is the truncation limit for raw version lines (design §5.1).
const versionLineMax = 120

// toolCandidates is the fixed tool probe table (task 5.3).
var toolCandidates = []string{
	"git", "docker", "kubectl", "python3", "python", "node", "go",
	"systemctl", "journalctl", "ss", "netstat", "curl", "jq", "rg", "tar",
}

// toolVersionArgs maps tools whose version flag differs from --version.
// Tools absent from the map use --version.
var toolVersionArgs = map[string][]string{
	"kubectl": {"version", "--client"},
	"go":      {"version"},
	"ss":      {"-V"},
}

// prober carries the (possibly injected) lookup/run functions and the
// per-item timeout so every probe path is testable offline.
type prober struct {
	look       func(name string) (string, error)
	run        func(ctx context.Context, path string, args []string) (string, error)
	customLook bool
	item       time.Duration
}

func newProber(opt Options) *prober {
	p := &prober{
		look: exec.LookPath,
		run:  runCombined,
		item: opt.ItemTimeout,
	}
	if opt.LookPath != nil {
		p.look = opt.LookPath
		p.customLook = true
	}
	if opt.RunCommand != nil {
		p.run = opt.RunCommand
	}
	if p.item <= 0 {
		p.item = ProbeItemTimeout
	}
	return p
}

// runCombined is the real command runner: combined stdout+stderr so that
// tools printing versions to stderr (busybox, python2, ...) still yield a
// version line. exec.CommandContext kills the process when ctx expires.
func runCombined(ctx context.Context, path string, args []string) (string, error) {
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	return string(out), err
}

// call runs one command under the item timeout. The command runs in its own
// goroutine so even an injected runner that ignores ctx and never returns
// cannot block the probe past its budget (TestProbeBudget). timedOut is
// true when the item (or total) budget expired before the command finished.
func (p *prober) call(ctx context.Context, path string, args []string) (out string, err error, timedOut bool) {
	ctx, cancel := context.WithTimeout(ctx, p.item)
	defer cancel()
	type result struct {
		out string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		o, e := p.run(ctx, path, args)
		ch <- result{o, e}
	}()
	select {
	case r := <-ch:
		return r.out, r.err, false
	case <-ctx.Done():
		return "", ctx.Err(), true
	}
}

// versionLine extracts the first non-empty line, trimmed and truncated to
// versionLineMax characters. Lines containing NUL bytes are skipped: they
// are UTF-16/binary noise (e.g. wsl.exe warnings on stderr), never a
// meaningful version line.
func versionLine(out string) string {
	for _, ln := range strings.Split(out, "\n") {
		if strings.ContainsRune(ln, 0) {
			continue
		}
		ln = strings.TrimSpace(strings.TrimRight(ln, "\r"))
		if ln == "" {
			continue
		}
		if utf8.RuneCountInString(ln) > versionLineMax {
			r := []rune(ln)
			return string(r[:versionLineMax])
		}
		return ln
	}
	return ""
}

// probeVersion runs one version command and returns its first line,
// truncated to 120 characters (design §5.2). Uses the default real runner.
func probeVersion(ctx context.Context, path string, args []string) string {
	return newProber(Options{}).version(ctx, path, args)
}

// version is the injectable form of probeVersion. A non-zero exit status is
// tolerated as long as some output was produced (busybox exits 1 on a bare
// run); a timeout yields an empty string.
func (p *prober) version(ctx context.Context, path string, args []string) string {
	out, _, timedOut := p.call(ctx, path, args)
	if timedOut {
		return ""
	}
	return versionLine(out)
}

// versionWithTimeout additionally reports whether the probe timed out, so
// callers can append a ProbeWarnings entry (requirement 4.5).
func (p *prober) versionWithTimeout(ctx context.Context, path string, args []string) (string, bool) {
	out, _, timedOut := p.call(ctx, path, args)
	if timedOut {
		return "", true
	}
	return versionLine(out), false
}

var semverRe = regexp.MustCompile(`(\d+)(?:\.(\d+))?`)

// parseSemver extracts the first two numeric segments of a version line.
// Failure (no digits at all) returns 0, 0 (design §5.2).
func parseSemver(line string) (major, minor int) {
	m := semverRe.FindStringSubmatch(line)
	if m == nil {
		return 0, 0
	}
	major, _ = strconv.Atoi(m[1])
	if m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major, minor
}

// probeTools probes the tool candidate table concurrently (design §5.2).
func probeTools(ctx context.Context) []Tool {
	tools, _ := newProber(Options{}).probeTools(ctx)
	return tools
}

func (p *prober) probeTools(ctx context.Context) ([]Tool, []string) {
	type slot struct {
		tool Tool
		args []string
	}
	var slots []slot
	for _, name := range toolCandidates {
		path, err := p.look(name)
		if err != nil {
			continue
		}
		args := toolVersionArgs[name]
		if args == nil {
			args = []string{"--version"}
		}
		slots = append(slots, slot{Tool{Name: name, Path: path}, args})
	}
	out := make([]Tool, len(slots))
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		warns []string
	)
	for i, s := range slots {
		wg.Add(1)
		go func(i int, s slot) {
			defer wg.Done()
			v, timedOut := p.versionWithTimeout(ctx, s.tool.Path, s.args)
			s.tool.Version = v
			if timedOut {
				mu.Lock()
				warns = append(warns, fmt.Sprintf("tool %s: version probe timed out after %s; reported with empty version", s.tool.Name, p.item))
				mu.Unlock()
			}
			out[i] = s.tool
		}(i, s)
	}
	wg.Wait()
	return out, warns
}

// probeOps probes the input/screen backends under the item budget. A backend
// that hangs degrades to supported=false + probe_timeout warning, never an
// abort (same discipline as ProbeWarnings, requirement 3.4).
func (p *prober) probeOps(ctx context.Context, hidB hid.Backend, capB screencap.Backend) (hid.Support, ScreenSupport, []string) {
	if hidB == nil {
		hidB = hid.Default()
	}
	if capB == nil {
		capB = screencap.Default()
	}
	var warns []string
	ictx, icancel := context.WithTimeout(ctx, p.item)
	inCh := make(chan hid.Support, 1)
	go func() { inCh <- hidB.Probe() }()
	var in hid.Support
	select {
	case in = <-inCh:
	case <-ictx.Done():
		in = hid.Support{Supported: false, Reason: "probe_timeout"}
		warns = append(warns, fmt.Sprintf("input probe timed out after %s", p.item))
	}
	icancel()

	sctx, scancel := context.WithTimeout(ctx, p.item)
	scCh := make(chan ScreenSupport, 1)
	go func() {
		sup, mons := capB.Probe()
		scCh <- ScreenSupport{Support: sup, Monitors: mons}
	}()
	var sc ScreenSupport
	select {
	case sc = <-scCh:
	case <-sctx.Done():
		sc = ScreenSupport{Support: hid.Support{Supported: false, Reason: "probe_timeout"}}
		warns = append(warns, fmt.Sprintf("screen probe timed out after %s", p.item))
	}
	scancel()
	return in, sc, warns
}

// decodeUTF16LE decodes UTF-16LE bytes, stripping a leading BOM if present.
// It lives in this platform-neutral file (rather than probe_windows.go) so
// the decode logic is unit-testable on every OS (TestWSLDecodeUTF16).
func decodeUTF16LE(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
	}
	if len(b)%2 == 1 {
		b = b[:len(b)-1] // drop a trailing odd byte
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return string(utf16.Decode(u))
}

// parseWSLList decodes the UTF-16LE (BOM-prefixed) output of `wsl -l -q`
// and cleans it into one distro name per line. Reading it as UTF-8 would
// yield NUL-riddled mojibake — the pitfall called out in design §5.2.
func parseWSLList(b []byte) []string {
	text := decodeUTF16LE(b)
	var out []string
	for _, ln := range strings.Split(text, "\n") {
		ln = strings.TrimSpace(strings.ReplaceAll(ln, "\x00", ""))
		ln = strings.TrimRight(ln, "\r")
		ln = strings.TrimSpace(ln)
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

// wslDistros enumerates WSL distros via `wsl.exe -l -q`. When wsl.exe is
// absent (or the call fails/times out) it returns nil without an error.
func (p *prober) wslDistros(ctx context.Context) []string {
	path, err := p.look("wsl.exe")
	if err != nil {
		return nil
	}
	out, err, timedOut := p.call(ctx, path, []string{"-l", "-q"})
	// wsl.exe exits non-zero (with a UTF-16 help/error message) when WSL or
	// distros are missing; that message must not be parsed as distro names.
	if timedOut || err != nil {
		return nil
	}
	// string->[]byte is a lossless byte round-trip in Go, so the raw
	// UTF-16LE bytes survive the runner's string return type.
	return parseWSLList([]byte(out))
}

// IsElevated reports whether this process runs with administrator / root rights.
func IsElevated() bool { return isElevated() }
