//go:build windows

package cli

import (
	"fmt"
	"io"
)

func requireDaemonOS(stderr io.Writer, cmd string) int {
	fmt.Fprintf(stderr, "sdf %s: daemon mode is not supported on Windows; use sdf serve in the foreground\n", cmd)
	return 1
}

func processAlive(pid int) bool {
	return false
}

func stopDaemon(pid int) error {
	return fmt.Errorf("daemon mode is not supported on Windows")
}

func startDaemon(home string, opts serveOpts) (int, error) {
	return 0, fmt.Errorf("daemon mode is not supported on Windows")
}

func cmdDaemon(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "sdf: daemon mode is not supported on Windows")
	return 1
}
