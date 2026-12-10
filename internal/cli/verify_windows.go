//go:build windows

package cli

import "os/exec"

// prepareGoCmd keeps CommandContext's plain process kill. Windows has no
// signal that reaches the child's group. WaitDelay bounds pipes a
// grandchild may still hold after that kill.
func prepareGoCmd(cmd *exec.Cmd) {
	cmd.WaitDelay = goTestWaitDelay
}
