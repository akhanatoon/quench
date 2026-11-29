//go:build windows

package sandbox

import (
	"os/exec"
	"strconv"
)

// killProcessTree makes context cancellation/timeouts terminate the whole child tree.
// exec.CommandContext alone only kills cmd.exe and leaves its children running.
func killProcessTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
