//go:build !windows

package provider

import (
	"os/exec"
	"syscall"
	"time"
)

type processReaper struct {
	cmd *exec.Cmd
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
	if r.cmd.Process == nil {
		return nil
	}
	_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
	return nil
}

func (r *processReaper) Close() error {
	return nil
}
