package caps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// candidate is one row of the shell candidate tables (design §5.3).
type candidate struct {
	Name        string
	Family      Family
	Binaries    []string // LookPath candidates, in order
	VersionArgs []string
}

// unixCandidates: probe in this order; the order feeds recommended priority.
var unixCandidates = []candidate{
	{"bash", FamilyPOSIX, []string{"bash"}, []string{"--version"}},
	{"zsh", FamilyPOSIX, []string{"zsh"}, []string{"--version"}},
	{"ksh", FamilyPOSIX, []string{"ksh", "ksh93"}, []string{"--version"}},
	{"mksh", FamilyPOSIX, []string{"mksh"}, []string{"-c", "echo $KSH_VERSION"}},
	{"dash", FamilyPOSIX, []string{"dash"}, nil},         // no version flag
	{"ash", FamilyPOSIX, []string{"ash"}, nil},           // no version flag
	{"busybox", FamilyBusybox, []string{"busybox"}, nil}, // bare run, first line
	{"sh", FamilyPOSIX, []string{"sh"}, nil},             // no version flag
	{"fish", FamilyFish, []string{"fish"}, []string{"--version"}},
	{"nu", FamilyNu, []string{"nu"}, []string{"--version"}},
	{"tcsh", FamilyCsh, []string{"tcsh", "csh"}, []string{"--version"}},
}

// psVersionArgs is shared by pwsh and powershell (design §5.3).
var psVersionArgs = []string{"-NoProfile", "-Command", "$PSVersionTable.PSVersion.ToString()"}

// windowsCandidates; WSL distros are appended dynamically as wsl:<distro>.
var windowsCandidates = []candidate{
	{"pwsh", FamilyPowerShell, []string{"pwsh.exe"}, psVersionArgs},
	{"powershell", FamilyPowerShell, []string{"powershell.exe"}, psVersionArgs},
	{"cmd", FamilyCmd, []string{"cmd.exe"}, []string{"/d", "/s", "/c", "ver"}},
	{"bash", FamilyPOSIX, []string{"bash.exe"}, []string{"--version"}},
	{"sh", FamilyPOSIX, []string{"sh.exe"}, nil},
	{"nu", FamilyNu, []string{"nu.exe"}, []string{"--version"}},
	// wsl:<distro> rows come from wslDistros(); version command is
	// `wsl -d <distro> -- bash --version`.
}

// shellCandidates returns the table for the given GOOS.
func shellCandidates(goos string) []candidate {
	if goos == "windows" {
		return windowsCandidates
	}
	return unixCandidates
}

// isExecutable reports whether path is a runnable regular file.
func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return fi.Mode()&0111 != 0
}

// lookAllPath finds every PATH entry containing name, so multiple
// implementations of one shell (Git Bash vs MSYS2 vs Cygwin) are all
// discovered (requirement 4A.5).
func lookAllPath(name string) []string {
	var out []string
	seen := map[string]bool{}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		cand := filepath.Join(dir, name)
		if !isExecutable(cand) {
			continue
		}
		abs, err := filepath.Abs(cand)
		if err != nil {
			abs = cand
		}
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, abs)
	}
	return out
}

// lookCandidates resolves a candidate's binaries in order; the first binary
// with hits wins, and all of its implementations are returned.
func (p *prober) lookCandidates(c candidate) []string {
	for _, bin := range c.Binaries {
		if p.customLook {
			if path, err := p.look(bin); err == nil {
				return []string{path}
			}
			continue
		}
		if paths := lookAllPath(bin); len(paths) > 0 {
			return paths
		}
	}
	return nil
}

// disambiguate suffixes a duplicate shell name by path traits (design §5.3):
// Git -> -git, msys64/msys2 -> -msys, cygwin -> -cygwin, otherwise the
// lower-cased parent directory name.
func disambiguate(name, path string) string {
	switch {
	case strings.Contains(path, "Git"):
		return name + "-git"
	case strings.Contains(path, "msys64") || strings.Contains(path, "msys2"):
		return name + "-msys"
	case strings.Contains(strings.ToLower(path), "cygwin"):
		return name + "-cygwin"
	}
	parent := strings.ToLower(filepath.Base(filepath.Dir(path)))
	if parent == "" || parent == "." || parent == ".." || parent == string(filepath.Separator) {
		parent = "alt"
	}
	return name + "-" + parent
}

// assignShellNames keeps the original name for the first hit (in probe
// order) and disambiguates the rest, guaranteeing pairwise-unique names.
func assignShellNames(base string, paths []string) []string {
	names := make([]string, len(paths))
	used := map[string]bool{}
	for i, p := range paths {
		n := base
		if i > 0 {
			n = disambiguate(base, p)
		}
		cand := n
		for k := 2; used[cand]; k++ {
			cand = fmt.Sprintf("%s-%d", n, k)
		}
		used[cand] = true
		names[i] = cand
	}
	return names
}

// shellJob is one discovered implementation awaiting version/feature probes.
type shellJob struct {
	shell      Shell
	args       []string
	runVersion bool
}

// probeShells walks the candidate table and returns hit shells plus warnings.
func probeShells(ctx context.Context) ([]Shell, []string) {
	return newProber(Options{}).probeShells(ctx)
}

func (p *prober) probeShells(ctx context.Context) ([]Shell, []string) {
	var jobs []shellJob
	for _, c := range shellCandidates(runtime.GOOS) {
		paths := p.lookCandidates(c)
		if len(paths) == 0 {
			continue
		}
		names := assignShellNames(c.Name, paths)
		for i, path := range paths {
			jobs = append(jobs, shellJob{
				shell: Shell{Name: names[i], Family: c.Family, Path: path},
				args:  c.VersionArgs,
				// busybox has no version flag: a bare run prints the
				// version on its first line (design §5.3).
				runVersion: len(c.VersionArgs) > 0 || c.Name == "busybox",
			})
		}
	}
	if runtime.GOOS == "windows" {
		if wslPath, err := p.look("wsl.exe"); err == nil {
			for _, d := range p.wslDistros(ctx) {
				jobs = append(jobs, shellJob{
					shell:      Shell{Name: "wsl:" + d, Family: FamilyPOSIX, Path: wslPath},
					args:       []string{"-d", d, "--", "bash", "--version"},
					runVersion: true,
				})
			}
		}
	}

	out := make([]Shell, len(jobs))
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		warns []string
	)
	for i, j := range jobs {
		wg.Add(1)
		go func(i int, j shellJob) {
			defer wg.Done()
			s := j.shell
			if j.runVersion {
				v, timedOut := p.versionWithTimeout(ctx, s.Path, j.args)
				s.Version = v
				s.Major, s.Minor = parseSemver(v)
				if timedOut {
					mu.Lock()
					warns = append(warns, fmt.Sprintf("shell %s: version probe timed out after %s; reported with empty version", s.Name, p.item))
					mu.Unlock()
				}
			}
			p.probeShellFeatures(ctx, &s)
			out[i] = s
		}(i, j)
	}
	wg.Wait()
	return out, warns
}

// markDefault sets Default: Windows picks powershell (else cmd); Unix picks
// the entry matching $SHELL, else sh (design §5.3).
func markDefault(shells []Shell) {
	markDefaultFor(shells, runtime.GOOS, os.Getenv("SHELL"))
}

func markDefaultFor(shells []Shell, goos, shellEnv string) {
	if len(shells) == 0 {
		return
	}
	pick := -1
	if goos == "windows" {
		pick = indexOfShell(shells, "powershell")
		if pick < 0 {
			pick = indexOfShell(shells, "cmd")
		}
	} else {
		if shellEnv != "" {
			base := filepath.Base(shellEnv)
			for i, s := range shells {
				if s.Path == shellEnv || s.Name == base {
					pick = i
					break
				}
			}
		}
		if pick < 0 {
			pick = indexOfShell(shells, "sh")
		}
	}
	if pick < 0 {
		pick = 0 // keep Default set even on unusual machines
	}
	shells[pick].Default = true
}

func indexOfShell(shells []Shell, name string) int {
	for i, s := range shells {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// markRecommended sets exactly one Recommended per requirement 4A.6.
func markRecommended(shells []Shell) {
	markRecommendedFor(shells, runtime.GOOS)
}

func markRecommendedFor(shells []Shell, goos string) {
	best, bestRank := -1, -1
	for i, s := range shells {
		r := recommendRank(s, goos)
		if r < 0 {
			continue
		}
		if best < 0 || r < bestRank {
			best, bestRank = i, r
		}
	}
	if best >= 0 {
		shells[best].Recommended = true
	}
}

// recommendRank encodes the priority lists; -1 means "never recommend".
// fish, csh and nu are always excluded (requirement 4A.6).
func recommendRank(s Shell, goos string) int {
	isBash := s.Name == "bash" || strings.HasPrefix(s.Name, "bash-")
	if goos == "windows" {
		switch {
		case s.Name == "pwsh":
			return 0
		case s.Name == "powershell":
			return 1
		case isBash && (strings.Contains(s.Path, "Git") || strings.HasSuffix(s.Name, "-git")):
			return 2 // bash (Git)
		case s.Name == "cmd":
			return 3
		}
		return -1
	}
	switch {
	case isBash && s.Major >= 4:
		return 0
	case s.Name == "zsh":
		return 1
	case isBash: // bash 3.x (or unversioned bash)
		return 2
	case s.Name == "dash" || s.Name == "ash":
		return 3
	case s.Name == "sh":
		return 4
	}
	return -1
}

// probeShellFeatures fills Probed by really running the shell:
// `set -o pipefail`, echoing 你好 to verify UTF-8, and -l login mode.
func probeShellFeatures(ctx context.Context, s *Shell) {
	newProber(Options{}).probeShellFeatures(ctx, s)
}

func (p *prober) probeShellFeatures(ctx context.Context, s *Shell) {
	// WSL entries need `-d <distro> --` prefixes that Shell cannot carry;
	// their features stay unprobed rather than guessed.
	if strings.HasPrefix(s.Name, "wsl:") {
		return
	}
	var prefix []string
	switch s.Family {
	case FamilyPOSIX:
	case FamilyBusybox:
		prefix = []string{"sh"} // busybox itself is not a shell; use its sh applet
	case FamilyFish, FamilyCsh:
		// only the UTF-8 echo probe applies; POSIX syntax would fail
		out, _, timedOut := p.call(ctx, s.Path, []string{"-c", "echo 你好"})
		s.Probed.UTF8OK = !timedOut && strings.Contains(out, "你好")
		return
	default: // powershell, cmd, nu: POSIX probes do not apply
		return
	}
	withPrefix := func(args ...string) []string {
		return append(append([]string{}, prefix...), args...)
	}
	s.Probed.Pipefail = p.runOK(ctx, s.Path, withPrefix("-c", "set -o pipefail"))
	out, _, timedOut := p.call(ctx, s.Path, withPrefix("-c", "echo 你好"))
	s.Probed.UTF8OK = !timedOut && strings.Contains(out, "你好")
	s.Probed.Login = p.runOK(ctx, s.Path, withPrefix("-l", "-c", "exit 0"))
}

func (p *prober) runOK(ctx context.Context, path string, args []string) bool {
	_, err, timedOut := p.call(ctx, path, args)
	return !timedOut && err == nil
}
