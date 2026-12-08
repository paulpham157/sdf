//go:build unix

package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

// processArgs returns the command line for pid (best effort).
func processArgs(pid int) (string, error) {
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); err == nil {
		parts := strings.Split(string(b), "\x00")
		return strings.TrimSpace(strings.Join(parts, " ")), nil
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "args=").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func argsLookLikeSDF(args string) bool {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return false
	}
	base := filepath.Base(fields[0])
	if base == "sdf" || strings.HasPrefix(base, "sdf-") {
		return true
	}
	// macOS ps may show only the basename without a path separator match above.
	return base == "sdf"
}

func argsLookLikeOurDaemon(args string) bool {
	if !argsLookLikeSDF(args) {
		return false
	}
	for _, f := range strings.Fields(args) {
		if f == "__daemon" {
			return true
		}
	}
	return false
}

// processIsOurDaemon reports whether pid is this product's detached daemon
// child (argv contains __daemon and looks like sdf). If identity cannot be
// read, returns false so callers refuse to signal.
func processIsOurDaemon(pid int) bool {
	if pid <= 0 || !processAlive(pid) {
		return false
	}
	args, err := processArgs(pid)
	if err != nil || args == "" {
		return false
	}
	return argsLookLikeOurDaemon(args)
}

// processLooksLikeSDF reports whether pid's argv looks like an sdf binary.
func processLooksLikeSDF(pid int) bool {
	if pid <= 0 || !processAlive(pid) {
		return false
	}
	args, err := processArgs(pid)
	if err != nil || args == "" {
		return false
	}
	return argsLookLikeSDF(args)
}

// processHoldsDaemonSlot reports whether a live pid in the pid file should
// block a new start: our __daemon child, or any still-alive process (the
// O_EXCL claimer may be a short-lived sdf start parent).
func processHoldsDaemonSlot(pid int) bool {
	return pid > 0 && processAlive(pid)
}

// claimPIDFile creates ~/.sdf/sdf.pid with O_EXCL and writes this process's
// PID. A second concurrent claim fails while the first claimer (or daemon)
// is still alive. Call before spawning the daemon child.
func claimPIDFile(home string) error {
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 8; attempt++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_, writeErr := fmt.Fprintf(f, "%d\n", os.Getpid())
			closeErr := f.Close()
			if writeErr != nil {
				_ = os.Remove(path)
				return writeErr
			}
			if closeErr != nil {
				_ = os.Remove(path)
				return closeErr
			}
			return nil
		}
		if !os.IsExist(err) {
			return err
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				continue
			}
			return readErr
		}
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(body)))
		if parseErr == nil && processHoldsDaemonSlot(pid) {
			return fmt.Errorf("%w (pid %d)", errDaemonRunning, pid)
		}
		if remErr := os.Remove(path); remErr != nil && !os.IsNotExist(remErr) {
			return remErr
		}
	}
	return fmt.Errorf("could not claim pid file %s", path)
}

func stopDaemon(pid int) error {
	if !processIsOurDaemon(pid) {
		if processAlive(pid) {
			return fmt.Errorf("pid %d is not an sdf daemon; refusing to signal it", pid)
		}
		return fmt.Errorf("pid %d is not running", pid)
	}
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
	cmd.Env = os.Environ()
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
