//go:build windows

package hooks

import (
	"os/exec"
	"syscall"
)

// inOwnProcessGroup starts cmd in a new process group. Windows has no
// group kill, so a timeout kills the handler process itself; descendants
// that outlive it are released when WaitDelay closes the pipes.
func inOwnProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// killProcessGroup kills the handler process.
func killProcessGroup(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}

// killRestOfProcessGroup does nothing, since Windows has no group kill.
func killRestOfProcessGroup(*exec.Cmd) {}
