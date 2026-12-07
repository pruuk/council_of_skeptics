//go:build windows

package provider

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"
	"unsafe"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"golang.org/x/sys/windows"
)

type processReaper struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	job windows.Handle
}

func prepareProcessGroup(cmd *exec.Cmd, cred procutil.ReviewerCredential) (*processReaper, error) {
	if cred.Enabled {
		return nil, fmt.Errorf("%w: reviewer UID drop is not supported on Windows", secerr.ErrIsolation)
	}
	cmd.WaitDelay = 2 * time.Second
	r := &processReaper{cmd: cmd}
	cmd.Cancel = func() error {
		return r.Kill()
	}
	return r, nil
}

// Attach binds the started child process to an anonymous Windows Job Object
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so the entire process tree
// (including any grandchildren) is terminated on timeout, overflow, or Close.
// Tolerates ERROR_ACCESS_DENIED / ERROR_INVALID_PARAMETER when a fast child
// has already exited before assignment.
func (r *processReaper) Attach() error {
	if r.cmd.Process == nil {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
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
		_ = windows.CloseHandle(job)
		return err
	}

	hProc, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(r.cmd.Process.Pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(hProc)

	if err := windows.AssignProcessToJobObject(job, hProc); err != nil {
		_ = windows.CloseHandle(job)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return err
	}

	r.mu.Lock()
	r.job = job
	r.mu.Unlock()
	return nil
}

// Kill terminates the entire Job Object process tree and falls back to killing
// the direct child process if no Job Object was attached.
func (r *processReaper) Kill() error {
	r.mu.Lock()
	job := r.job
	r.job = 0
	r.mu.Unlock()

	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
	}
	if r.cmd.Process != nil {
		_ = r.cmd.Process.Kill()
	}
	return nil
}

// Close releases the Job Object handle (also terminating any stray descendants
// via JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE).
func (r *processReaper) Close() error {
	r.mu.Lock()
	job := r.job
	r.job = 0
	r.mu.Unlock()

	if job != 0 {
		return windows.CloseHandle(job)
	}
	return nil
}
