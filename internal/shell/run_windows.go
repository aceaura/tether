//go:build windows

package shell

import (
	"fmt"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"github.com/aceaura/tether/internal/caps"
	"golang.org/x/sys/windows"
)

// prepareCmdLine bypasses Go's MSVCRT-style argv escaping for cmd.exe,
// which parses its command line itself and does not understand \" — any
// embedded quote (e.g. a quoted redirect target) would be corrupted.
// /s makes cmd strip the outermost quotes and keep the script's own (design §6.2).
func prepareCmdLine(c *exec.Cmd, s caps.Shell, argv []string) {
	if s.Family != caps.FamilyCmd {
		return
	}
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.CmdLine = `"` + argv[0] + `" /d /s /c "` + argv[len(argv)-1] + `"`
}

// setProcAttr creates the child in a new process group so a stray
// Ctrl+Break aimed at our console does not reach it (design §6.4).
func setProcAttr(c *exec.Cmd) {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
}

// newJob creates a Job Object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE:
// closing the job handle kills every process still inside it, so even a
// missed killTree cannot leave the tree behind (design §6.4).
func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// assignJob opens the freshly started child and puts it into the job.
func assignJob(job windows.Handle, pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(job, h)
}

// killTree terminates every process in the job. When the job is
// unavailable (creation or assignment failed — e.g. Windows 7 and older
// do not support nested jobs and AssignProcessToJobObject fails when we
// are already inside one), it MUST fall back to taskkill /T /F instead
// of reporting an error (design §6.4).
func killTree(job windows.Handle, c *exec.Cmd) error {
	if job != 0 {
		if err := windows.TerminateJobObject(job, 1); err == nil {
			return nil
		}
		// Fall through to taskkill on any job failure.
	}
	if c.Process == nil {
		return nil
	}
	return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid)).Run()
}

// winTree owns the job handle; close releases it, and KILL_ON_JOB_CLOSE
// reaps anything still inside.
type winTree struct {
	job windows.Handle
	c   *exec.Cmd
}

func (t winTree) kill() error { return killTree(t.job, t.c) }
func (t winTree) close() {
	if t.job != 0 {
		windows.CloseHandle(t.job)
	}
}

// resumeAllThreads enumerates every thread of pid via a Toolhelp thread
// snapshot and resumes it. The child was created with CREATE_SUSPENDED,
// so nothing runs until this is called — after assignJob has put it into
// the job (design §6.4). os/exec does not expose thread handles, hence
// the hand-written enumeration.
func resumeAllThreads(pid int) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)

	resumed := 0
	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	for err = windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID != uint32(pid) {
			continue
		}
		h, oerr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if oerr != nil {
			return oerr
		}
		_, rerr := windows.ResumeThread(h)
		windows.CloseHandle(h)
		if rerr != nil {
			return rerr
		}
		resumed++
	}
	if err != windows.ERROR_NO_MORE_FILES {
		return err
	}
	if resumed == 0 {
		// A suspended process always has at least its primary thread;
		// finding none means we would leave it hanging forever.
		return fmt.Errorf("no threads found for pid %d", pid)
	}
	return nil
}

// startProcess performs setProcAttr → Start (CREATE_SUSPENDED) → assignJob
// → resumeAllThreads.
//
// The Start→assignJob race is eliminated (v1 task 15, design §6.4): the
// child is created with CREATE_SUSPENDED, so no thread runs — and no
// grandchild can spawn — before the process is inside the job. Only then
// are its threads enumerated via CreateToolhelp32Snapshot and resumed.
// If resuming fails the suspended process is killed and the error
// returned; a suspended zombie must never be left behind.
//
// Pre-Windows-8 does not support nested jobs: if assignJob fails we drop
// the job but STILL resume the threads (the child must run), and killTree
// falls back to taskkill /T /F; Run must NOT fail.
func startProcess(c *exec.Cmd) (treeKiller, error) {
	// Create the job before Start so it is ready while the child is
	// still suspended.
	job, jobErr := newJob()
	setProcAttr(c)
	c.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := c.Start(); err != nil {
		if jobErr == nil {
			windows.CloseHandle(job)
		}
		return nil, err
	}
	if jobErr == nil {
		if err := assignJob(job, c.Process.Pid); err != nil {
			// Nested-job or permission failure: continue without the
			// job; killTree falls back to taskkill /T /F.
			windows.CloseHandle(job)
			job = 0
		}
	}
	if err := resumeAllThreads(c.Process.Pid); err != nil {
		// Never leave a suspended zombie: terminate and reap the child.
		_ = c.Process.Kill()
		_ = c.Wait()
		if job != 0 {
			windows.CloseHandle(job)
		}
		return nil, fmt.Errorf("resume threads of pid %d: %w", c.Process.Pid, err)
	}
	return winTree{job: job, c: c}, nil
}
