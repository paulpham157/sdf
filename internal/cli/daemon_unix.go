//go:build unix

package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/paulpham157/sdf/internal/rotatelog"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

func requireDaemonOS(stderr io.Writer, cmd string) int {
	return 0
}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil
}

func stopDaemon(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := p.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = p.Signal(syscall.SIGKILL)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("pid %d did not exit", pid)
}

func startDaemon(home string, opts serveOpts) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return 0, err
	}
	args := append([]string{"__daemon"}, opts.argv()...)
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "SDF_HOME="+filepath.Join(home, sdfhome.DirName))
	cmd.Dir = home
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	if err := writePIDFile(home, pid); err != nil {
		return 0, err
	}
	// Wait briefly so a child that fails immediately is visible.
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return 0, fmt.Errorf("daemon exited immediately; see %s", mustLog(home))
		}
		time.Sleep(25 * time.Millisecond)
	}
	return pid, nil
}

func mustLog(home string) string {
	p, err := sdfhome.FullLogPath(home)
	if err != nil {
		return "~/.sdf/log/sdf.log"
	}
	return p
}

// cmdDaemon is the detached child. It is not listed in top-level help.
func cmdDaemon(args []string, stdout, stderr io.Writer) int {
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf daemon: home directory: %s\n", err)
		return 1
	}
	if err := sdfhome.EnsureLayout(home); err != nil {
		fmt.Fprintf(stderr, "sdf daemon: %s\n", displayErr(err))
		return 1
	}
	fullPath, err := sdfhome.FullLogPath(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf daemon: %s\n", err)
		return 1
	}
	errPath, err := sdfhome.ErrorLogPath(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf daemon: %s\n", err)
		return 1
	}
	maxBytes := rotatelog.DefaultMaxBytes
	maxFiles := rotatelog.DefaultMaxFiles
	if v := strings.TrimSpace(os.Getenv("SDF_LOG_MAX_BYTES")); v != "" {
		if n, err := parsePositiveInt64(v); err == nil {
			maxBytes = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("SDF_LOG_MAX_FILES")); v != "" {
		if n, err := parsePositiveInt(v); err == nil {
			maxFiles = n
		}
	}
	full, err := rotatelog.Open(fullPath, maxBytes, maxFiles)
	if err != nil {
		fmt.Fprintf(stderr, "sdf daemon: open log: %s\n", displayErr(err))
		return 1
	}
	errLog, err := rotatelog.Open(errPath, maxBytes, maxFiles)
	if err != nil {
		_ = full.Close()
		fmt.Fprintf(stderr, "sdf daemon: open error log: %s\n", displayErr(err))
		return 1
	}
	tee := &rotatelog.Tee{
		Primary: full,
		Errors:  errLog,
		IsError: isDaemonErrorLine,
	}
	defer tee.Close()
	if err := writePIDFile(home, os.Getpid()); err != nil {
		fmt.Fprintf(tee, "sdf daemon: write pid: %s\n", err)
		return 1
	}
	// Reuse serve parsing without loading config again: parent already merged.
	opts, code := parseServeArgs(args, "serve", tee, tee, false)
	if code != 0 {
		return code
	}
	return runServe(opts, tee, tee)
}

func isDaemonErrorLine(p []byte) bool {
	lower := strings.ToLower(string(p))
	return strings.Contains(lower, "error") ||
		strings.Contains(lower, "fatal") ||
		strings.Contains(lower, "warning:")
}

func parsePositiveInt64(v string) (int64, error) {
	var n int64
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("not a number")
		}
		n = n*10 + int64(r-'0')
	}
	if n <= 0 {
		return 0, fmt.Errorf("not positive")
	}
	return n, nil
}

func parsePositiveInt(v string) (int, error) {
	n, err := parsePositiveInt64(v)
	return int(n), err
}
