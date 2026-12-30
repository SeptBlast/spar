//go:build unix

package cloud

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup makes cancelling cmd end everything it started.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
