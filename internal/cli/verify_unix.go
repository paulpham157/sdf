//go:build !windows

package cli

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// prepareGoCmd puts the go test process in its own group and kills that
// group when the run context ends. Killing only the direct child leaves
// the test binary running. WaitDelay is the backstop when a grandchild
// has left the group and still holds a pipe.
func prepareGoCmd(cmd *exec.Cmd) {
	cmd.WaitDelay = goTestWaitDelay
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err != nil && errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
