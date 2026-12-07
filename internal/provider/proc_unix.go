//go:build !windows

package provider

import (
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
)

type processReaper struct {
	cmd    *exec.Cmd
	killed atomic.Bool
}

func prepareProcessGroup(cmd *exec.Cmd) *processReaper {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	r := &processReaper{cmd: cmd}
	cmd.Cancel = func() error {
		return r.Kill()
	}
	return r
}

func (r *processReaper) Attach() error {
	return nil
}

func (r *processReaper) Kill() error {
	if r.cmd == nil || r.cmd.Process == nil || r.cmd.Process.Pid <= 0 {
		return nil
	}
	if !r.killed.CompareAndSwap(false, true) {
		return nil
	}
	_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
	return nil
}

func (r *processReaper) Close() error {
	return r.Kill()
}
