//go:build !windows

package sandbox

import (
	"os/exec"
	"syscall"
)

// killProcessTree runs the child in its own process group and kills the whole group
// on cancellation/timeout, so `sh -c` grandchildren do not outlive the check.
func killProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
