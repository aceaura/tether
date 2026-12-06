// Package caps probes the local environment (shells, tools, OS facts) and
// produces the capabilities manifest reported by the agent (design §5).
//
// Hard constraint (design §0): this package must NOT import
// internal/transport — probing must be unit-testable without any network.
package caps

import (
	"context"
	"os"
	"os/user"
	"runtime"
	"sync"
	"time"

	"github.com/aceaura/tether/internal/guimode"
	"github.com/aceaura/tether/internal/hid"
	"github.com/aceaura/tether/internal/screencap"
)

// Probe budget constants (requirement 4.5): the whole probe must finish
// within ProbeTotalBudget; a single version/feature probe gets at most
// ProbeItemTimeout. Timed-out items are reported with an empty Version plus
// a human-readable entry in ProbeWarnings instead of failing the probe.
const (
	ProbeTotalBudget = 10 * time.Second
	ProbeItemTimeout = 2 * time.Second
)

// Capabilities is the manifest uploaded on agent handshake (design §5.1).
type Capabilities struct {
	OS               string        `json:"os"`   // runtime.GOOS
	Arch             string        `json:"arch"` // runtime.GOARCH
	OSVersion        string        `json:"os_version"`
	User             string        `json:"user"`
	Hostname         string        `json:"hostname"`
	Elevated         bool          `json:"elevated"`
	Shells           []Shell       `json:"shells"`
	ShellDefault     string        `json:"shell_default"`     // requirement 4A.9
	ShellRecommended string        `json:"shell_recommended"` // requirement 4A.9
	Tools            []Tool        `json:"tools"`
	Codepage         int           `json:"codepage,omitempty"` // Windows only
	Cwd              string        `json:"cwd"`
	HomeDir          string        `json:"home_dir"`
	PathSep          string        `json:"path_sep"`
	Mode             string        `json:"mode"` // gui | shell
	TTLLeftS         int64         `json:"ttl_left_sec"`
	Long             bool          `json:"long"` // long-lived session: no TTL / idle timeout, re-pair instead of exit (requirement 3.7)
	AgentVersion     string        `json:"agent_version"`
	ProbeWarnings    []string      `json:"probe_warnings,omitempty"`
	Input            hid.Support   `json:"input"`
	Screen           ScreenSupport `json:"screen"`
}

// ScreenSupport is the screen-capture capability plus the monitor layout in
// DPI-aware absolute pixels (requirement 3.1).
type ScreenSupport struct {
	hid.Support
	Monitors []screencap.Monitor `json:"monitors,omitempty"`
}

// Family is the dialect family of a shell (requirement 4A.3). fish, csh and
// cmd are NOT POSIX and must never be classified as FamilyPOSIX.
type Family string

const (
	FamilyPOSIX      Family = "posix"      // bash zsh sh dash ash ksh mksh
	FamilyPowerShell Family = "powershell" // powershell 5.x / pwsh 7+
	FamilyCmd        Family = "cmd"
	FamilyFish       Family = "fish"
	FamilyNu         Family = "nu"
	FamilyBusybox    Family = "busybox"
	FamilyCsh        Family = "csh" // tcsh/csh
)

// Shell describes one probed shell. Name is unique within the manifest and
// is the value accepted by `exec --shell` (requirement 4A.5).
type Shell struct {
	Name        string `json:"name"` // unique within the manifest
	Family      Family `json:"family"`
	Path        string `json:"path"`
	Version     string `json:"version"` // raw version line, truncated to 120 chars
	Major       int    `json:"major"`
	Minor       int    `json:"minor"`
	Default     bool   `json:"default"`     // platform default shell
	Recommended bool   `json:"recommended"` // best shell for harness scripting
	Probed      Probed `json:"probed"`
}

// Probed holds feature flags verified by actually running the shell.
type Probed struct {
	Pipefail bool `json:"pipefail"` // supports set -o pipefail
	UTF8OK   bool `json:"utf8_ok"`  // echoes non-ASCII without mojibake
	Login    bool `json:"login"`    // usable in -l login mode
}

// Tool describes one probed auxiliary tool.
type Tool struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Version string `json:"version"`
}

// Options tunes Probe. The zero value probes the real machine with the
// default budgets. The function fields exist so tests can inject fake
// lookups and command runners (e.g. a command that never returns for
// TestProbeBudget) without touching the network or the real PATH.
type Options struct {
	AgentVersion string // reported as-is in Capabilities.AgentVersion
	TTLLeftSec   int64  // reported as-is in Capabilities.TTLLeftS

	// Long is reported as-is in Capabilities.Long: the session was created
	// in long-lived mode (no TTL / idle timeout).
	Long bool

	// Mode is guimode.GUI or guimode.Shell; empty means gui. In shell mode
	// the ops probe is skipped and Input/Screen report reason "shell_mode".
	Mode string

	// TotalBudget overrides ProbeTotalBudget when > 0.
	TotalBudget time.Duration
	// ItemTimeout overrides ProbeItemTimeout when > 0.
	ItemTimeout time.Duration

	// LookPath overrides exec.LookPath when non-nil. When set, only a
	// single implementation per candidate binary is considered.
	LookPath func(name string) (string, error)
	// RunCommand runs path with args and returns combined stdout+stderr.
	// When nil, exec.CommandContext is used. Injected implementations may
	// ignore ctx; Probe enforces the item timeout regardless.
	RunCommand func(ctx context.Context, path string, args []string) (string, error)

	// HID and Cap override the ops backends probed for Input/Screen; nil
	// uses hid.Default()/screencap.Default(). Tests inject fakes here.
	HID hid.Backend
	Cap screencap.Backend
}

// ShellByName looks up a shell by its unique manifest name; used by exec to
// validate --shell (requirement 4.3).
func (c Capabilities) ShellByName(n string) (Shell, bool) {
	for _, s := range c.Shells {
		if s.Name == n {
			return s, true
		}
	}
	return Shell{}, false
}

// ShellNames returns every available shell name, for rejection messages.
func (c Capabilities) ShellNames() []string {
	names := make([]string, 0, len(c.Shells))
	for _, s := range c.Shells {
		names = append(names, s.Name)
	}
	return names
}

// Probe is the entry point: it runs all probes concurrently under the total
// budget and degrades timed-out items to warnings instead of failing.
func Probe(ctx context.Context, opt Options) Capabilities {
	p := newProber(opt)
	budget := opt.TotalBudget
	if budget <= 0 {
		budget = ProbeTotalBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	mode := opt.Mode
	if mode == "" {
		mode = guimode.GUI
	}
	c := Capabilities{
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		User:         currentUser(),
		Elevated:     isElevated(),
		Codepage:     consoleCodepage(),
		PathSep:      string(os.PathSeparator),
		Mode:         mode,
		TTLLeftS:     opt.TTLLeftSec,
		Long:         opt.Long,
		AgentVersion: opt.AgentVersion,
	}
	c.Hostname, _ = os.Hostname()
	c.Cwd, _ = os.Getwd()
	c.HomeDir = homeDir()

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex // guards warnings only; fields below are disjoint
		warns []string
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		shells, w := p.probeShells(ctx)
		c.Shells = shells
		mu.Lock()
		warns = append(warns, w...)
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		tools, w := p.probeTools(ctx)
		c.Tools = tools
		mu.Lock()
		warns = append(warns, w...)
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		c.OSVersion = osVersion(ctx)
	}()
	if mode == guimode.Shell {
		c.Input = hid.Support{Reason: "shell_mode"}
		c.Screen = ScreenSupport{Support: hid.Support{Reason: "shell_mode"}}
	} else {
		wg.Add(1)
		go func() {
			defer wg.Done()
			in, sc, w := p.probeOps(ctx, opt.HID, opt.Cap)
			c.Input = in
			c.Screen = sc
			mu.Lock()
			warns = append(warns, w...)
			mu.Unlock()
		}()
	}
	wg.Wait()

	markDefault(c.Shells)
	markRecommended(c.Shells)
	c.ShellDefault = defaultShellName(c.Shells)
	c.ShellRecommended = recommendedShellName(c.Shells)
	c.ProbeWarnings = warns
	return c
}

// defaultShellName returns the Default-marked shell, falling back to the
// platform default name so the top-level field is never empty (task 5.7).
func defaultShellName(shells []Shell) string {
	for _, s := range shells {
		if s.Default {
			return s.Name
		}
	}
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return "sh"
}

func recommendedShellName(shells []Shell) string {
	for _, s := range shells {
		if s.Recommended {
			return s.Name
		}
	}
	return ""
}

// currentUser resolves the user name in the order required by the spec:
// user.Current() -> $USER / $USERNAME -> "unknown". This stays functional
// with CGO_ENABLED=0 where user.Current may fail on Unix.
func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	for _, k := range []string{"USER", "USERNAME"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return "unknown"
}

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	for _, k := range []string{"HOME", "USERPROFILE"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
