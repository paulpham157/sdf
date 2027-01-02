//go:build windows

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/paulpham157/sdf/internal/rotatelog"
	"github.com/paulpham157/sdf/internal/sdfhome"
	"golang.org/x/sys/windows"
)

func requireDaemonOS(stderr io.Writer, cmd string) int {
	return 0
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func processArgs(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return queryProcessCommandLine(h)
}

func queryProcessCommandLine(h windows.Handle) (string, error) {
	var n uint32
	_ = windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, nil, 0, &n)
	if n == 0 {
		n = 1024
	}
	for attempt := 0; attempt < 3; attempt++ {
		buf := make([]byte, n)
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n)
		if err != nil {
			if n > uint32(len(buf)) {
				continue
			}
			return "", err
		}
		us := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
		if us.Buffer == nil || us.Length == 0 {
			return "", nil
		}
		return windows.UTF16ToString(unsafe.Slice(us.Buffer, us.Length/2)), nil
	}
	return "", fmt.Errorf("command line did not fit")
}

func splitWindowsArgs(args string) []string {
	var out []string
	var b strings.Builder
	inQuote := false
	for i := 0; i < len(args); i++ {
		c := args[i]
		switch {
		case c == '"':
			inQuote = !inQuote
		case (c == ' ' || c == '\t') && !inQuote:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteByte(c)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

func windowsBinaryBase(arg string) string {
	base := strings.ToLower(filepath.Base(arg))
	return strings.TrimSuffix(base, ".exe")
}

func argsLookLikeSDF(args string) bool {
	fields := splitWindowsArgs(args)
	if len(fields) == 0 {
		return false
	}
	base := windowsBinaryBase(fields[0])
	return base == "sdf" || strings.HasPrefix(base, "sdf-")
}

func argsLookLikeOurDaemon(args string) bool {
	if !argsLookLikeSDF(args) {
		return false
	}
	for _, f := range splitWindowsArgs(args) {
		if f == "__daemon" {
			return true
		}
	}
	return false
}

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

func processHoldsDaemonSlot(pid int) bool {
	return pid > 0 && processAlive(pid)
}

func claimPIDFile(home string) error {
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 8; attempt++ {
		tmp, err := stagePIDFile(filepath.Dir(path), os.Getpid())
		if err != nil {
			return err
		}
		linkErr := os.Link(tmp, path)
		_ = os.Remove(tmp)
		if linkErr == nil {
			return nil
		}
		if !os.IsExist(linkErr) {
			return linkErr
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

func lockDaemonSlot(home string, mkdir bool) (func(), error) {
	path, err := daemonLockPath(home)
	if err != nil {
		return nil, err
	}
	if mkdir {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(daemonLockWait)
	for {
		err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) && !errors.Is(err, windows.ERROR_IO_PENDING) {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("%w (waited %s for %s)", errDaemonSlotBusy, daemonLockWait, path)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return func() {
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
		_ = f.Close()
	}, nil
}

func stopDaemon(pid int) error {
	if !processIsOurDaemon(pid) {
		if processAlive(pid) {
			return fmt.Errorf("pid %d is not an sdf daemon; refusing to signal it", pid)
		}
		return fmt.Errorf("pid %d is not running", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if !processAlive(pid) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)
	if err := windows.TerminateProcess(h, 1); err != nil {
		if !processAlive(pid) {
			return nil
		}
		return err
	}
	event, err := windows.WaitForSingleObject(h, 8000)
	if err != nil {
		return err
	}
	if event == windows.WAIT_OBJECT_0 || !processAlive(pid) {
		return nil
	}
	return fmt.Errorf("pid %d did not exit", pid)
}

func startDaemon(home string, opts ServeOpts) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return 0, err
	}
	args, env := daemonChild(opts, os.Environ())
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.Dir = home
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	if err := writePIDFile(home, pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Process.Release()
		return 0, err
	}
	_ = cmd.Process.Release()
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
	opts, code := parseServeArgs(args, "serve", tee, tee, false)
	if code != 0 {
		return code
	}
	os.Unsetenv("SDF_OTLP_TOKEN")
	os.Unsetenv("SDF_OTLP_TOKEN_FILE")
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
