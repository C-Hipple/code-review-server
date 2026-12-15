//go:build unix

package pluginkit

import (
	"os/exec"
	"syscall"
)

// startInGroup starts cmd in a process group of its own and has its context
// kill the whole group, so a timed-out "go test" takes its test binary with
// it.
func startInGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
}
