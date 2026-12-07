//go:build !windows

package provider

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

type processReaper struct {
	cmd     *exec.Cmd
	once    sync.Once
	killErr error
}

func prepareProcessGroup(cmd *exec.Cmd, cred procutil.ReviewerCredential) (*processReaper, error) {
	attr := &syscall.SysProcAttr{Setpgid: true}
	if cred.Enabled {
		attr.Credential = &syscall.Credential{
			Uid:    cred.UID,
			Gid:    cred.GID,
			Groups: []uint32{cred.GID},
		}
	}
	cmd.SysProcAttr = attr
	cmd.WaitDelay = 2 * time.Second
	r := &processReaper{cmd: cmd}
	cmd.Cancel = func() error {
		return r.Kill()
	}
	return r, nil
}

func (r *processReaper) Attach() error {
	return nil
}

func (r *processReaper) Kill() error {
	if r.cmd == nil || r.cmd.Process == nil || r.cmd.Process.Pid <= 0 {
		return nil
	}
	r.once.Do(func() {
		err := syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
		if err == nil || errors.Is(err, syscall.ESRCH) {
			return
		}
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			r.killErr = fmt.Errorf("%w: failed to kill reviewer process group %d (missing CAP_KILL?): %v", secerr.ErrIsolation, r.cmd.Process.Pid, err)
			return
		}
		r.killErr = fmt.Errorf("kill process group %d: %w", r.cmd.Process.Pid, err)
	})
	return r.killErr
}

func (r *processReaper) Close() error {
	return r.Kill()
}
