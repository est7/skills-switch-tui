//go:build !windows

package hooks

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// inOwnProcessGroup starts cmd as the leader of a new process group, so a
// timeout can kill everything the handler started.
func inOwnProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup sends SIGKILL to cmd's whole process group.
func killProcessGroup(cmd *exec.Cmd) error {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// killRestOfProcessGroup kills what killProcessGroup missed: a process that
// is being forked while the signal is sent does not get it. It is for a cmd
// that was waited for, and sends the signal until the group is empty.
func killRestOfProcessGroup(cmd *exec.Cmd) {
	for deadline := time.Now().Add(childWaitDelay); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if errors.Is(syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL), syscall.ESRCH) {
			return
		}
	}
}
