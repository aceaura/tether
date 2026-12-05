package elevate

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pollInterval      = 300 * time.Millisecond
	authorizeTimeout  = 20 * time.Second
	launcherStderrMax = 4096
)

// Options describes the elevated agent to start.
type Options struct {
	// Binary is the agent executable to re-launch.
	Binary string
	// Args are the agent flags; they must not contain -elevate.
	Args []string
	// Env is handed to the wrapper explicitly: elevation starts a fresh process
	// tree, so nothing (proxy settings in particular) is inherited.
	Env map[string]string
	// Dir holds the wrapper scripts, agent.log, pid.txt and exit.txt.
	Dir string
}

// Session is a running elevated agent. Lines carries the elevated agent's
// output plus status lines and closes when the session ends; Done closes at the
// same moment. Stopping needs a second authorization prompt: a non-elevated
// process cannot signal an elevated one.
type Session struct {
	dir      string
	logPath  string
	pidPath  string
	exitPath string

	lines   chan string
	done    chan struct{}
	stopReq chan struct{}
	tail    *tail
	started time.Time

	mu             sync.Mutex
	pid            int
	sawPid         bool
	finished       bool
	killAsked      bool
	exitCode       int
	launcherDone   bool
	launcherCode   int
	launcherStderr string
}

// Start writes the wrapper scripts and launches the agent behind the OS
// elevation prompt. The authorization dialog has to be confirmed by the holder;
// nothing is elevated silently.
func Start(o Options) (*Session, error) {
	values := append([]string{o.Binary, o.Dir}, o.Args...)
	for _, v := range o.Env {
		values = append(values, v)
	}
	if bad := firstUnsafe(values...); bad != "" {
		return nil, fmt.Errorf("refusing to elevate: %q contains a quote or a line break", bad)
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	s := &Session{
		dir:      o.Dir,
		logPath:  filepath.Join(o.Dir, "agent.log"),
		pidPath:  filepath.Join(o.Dir, "pid.txt"),
		exitPath: filepath.Join(o.Dir, "exit.txt"),
		lines:    make(chan string, 256),
		done:     make(chan struct{}),
		stopReq:  make(chan struct{}, 1),
		started:  time.Now(),
	}
	for _, p := range []string{s.logPath, s.pidPath, s.exitPath} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	f, err := os.OpenFile(s.logPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := s.writeScripts(o); err != nil {
		return nil, err
	}
	s.tail = &tail{path: s.logPath}

	cmd := launchCommand(s.dir)
	var stderr bytes.Buffer
	cmd.Stdout = nil
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		err := cmd.Wait()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			code = -1
		}
		s.mu.Lock()
		s.launcherStderr = truncate(strings.TrimSpace(stderr.String()), launcherStderrMax)
		s.mu.Unlock()
		s.launcherExit(code)
	}()
	go s.supervise()
	return s, nil
}

func (s *Session) writeScripts(o Options) error {
	if runtime.GOOS == "windows" {
		run := filepath.Join(s.dir, "run.cmd")
		if err := os.WriteFile(run, []byte(runCmd(o.Binary, o.Args, o.Env, s.logPath)), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(s.dir, "launch.ps1"), []byte(launchPs1(s.dir)), 0o600)
	}
	return os.WriteFile(filepath.Join(s.dir, "run.sh"), []byte(runSh(o.Binary, o.Args, o.Env, s.logPath, s.dir)), 0o700)
}

// Lines yields the elevated agent's output. It is closed when the session ends.
func (s *Session) Lines() <-chan string { return s.lines }

// Done closes when the session ends (exit.txt written, launcher refused, or
// the authorization timed out).
func (s *Session) Done() <-chan struct{} { return s.done }

// PID is the elevated agent's process id, 0 until pid.txt shows up.
func (s *Session) PID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pid
}

// ExitCode is the elevated agent's exit code, -1 when it never started.
func (s *Session) ExitCode() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitCode
}

// Stop asks the OS to terminate the elevated agent. This needs a second
// authorization prompt; a non-elevated parent cannot signal an elevated child.
func (s *Session) Stop() {
	select {
	case s.stopReq <- struct{}{}:
	default:
	}
}

func (s *Session) supervise() {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	defer close(s.lines)
	for {
		select {
		case <-ticker.C:
		case <-s.stopReq:
			s.handleStop()
		}
		if s.step() {
			return
		}
	}
}

func (s *Session) step() bool {
	for _, line := range s.tail.pump() {
		s.emit(line)
	}
	s.mu.Lock()
	sawPid := s.sawPid
	s.mu.Unlock()
	if !sawPid {
		if pid, ok := readInt(s.pidPath); ok {
			s.mu.Lock()
			s.pid, s.sawPid = pid, true
			s.mu.Unlock()
		}
	}
	if code, ok := readInt(s.exitPath); ok {
		for _, line := range s.tail.pump() {
			s.emit(line)
		}
		s.finish(code)
		return true
	}
	s.mu.Lock()
	launcherDone, launcherCode, launcherStderr := s.launcherDone, s.launcherCode, s.launcherStderr
	sawPid = s.sawPid
	s.mu.Unlock()
	if !sawPid && launcherDone {
		if launcherCode != 0 {
			msg := fmt.Sprintf("提权启动被取消或失败（退出码 %d）", launcherCode)
			if first := firstLine(launcherStderr); first != "" {
				msg += "：" + first
			}
			s.emit(msg)
			s.finish(-1)
			return true
		}
		// Windows: the outer shell exits as soon as UAC is accepted, before the
		// elevated wrapper has written its pid file.
		if time.Since(s.started) > authorizeTimeout {
			s.emit("等待提权授权超时：没有检测到授权确认")
			s.finish(-1)
			return true
		}
	}
	return false
}

func (s *Session) handleStop() {
	s.mu.Lock()
	if s.finished || s.killAsked {
		s.mu.Unlock()
		return
	}
	pid := s.pid
	if pid == 0 {
		s.mu.Unlock()
		s.emit("提权会话还没拿到进程号，请在授权窗口里直接结束它")
		return
	}
	s.killAsked = true
	s.mu.Unlock()
	cmd := killCommand(pid)
	if err := cmd.Start(); err != nil {
		s.mu.Lock()
		s.killAsked = false
		s.mu.Unlock()
		s.emit("停止提权会话失败：" + err.Error())
		return
	}
	go func() { _ = cmd.Wait() }()
}

// emit is called from the supervise goroutine only, which is also the only
// writer that closes s.lines.
func (s *Session) emit(line string) {
	s.mu.Lock()
	finished := s.finished
	s.mu.Unlock()
	if finished {
		return
	}
	s.lines <- line
}

func (s *Session) finish(code int) {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return
	}
	s.finished = true
	s.exitCode = code
	s.mu.Unlock()
	close(s.done)
}

func (s *Session) launcherExit(code int) {
	s.mu.Lock()
	s.launcherDone = true
	s.launcherCode = code
	s.mu.Unlock()
}

func readInt(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false // Set-Content may still be mid-write
	}
	return v, true
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
