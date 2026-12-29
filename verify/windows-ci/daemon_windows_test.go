//go:build windows

package cli_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	windowsDaemonBinOnce sync.Once
	windowsDaemonBinPath string
	windowsDaemonBinErr  error
)

func windowsDaemonBinary(t *testing.T) string {
	t.Helper()
	windowsDaemonBinOnce.Do(func() {
		root, err := windowsFindModuleRoot()
		if err != nil {
			windowsDaemonBinErr = err
			return
		}
		dir, err := os.MkdirTemp("", "sdf-daemon-bin-*")
		if err != nil {
			windowsDaemonBinErr = err
			return
		}
		windowsDaemonBinPath = filepath.Join(dir, "sdf.exe")
		cmd := exec.Command("go", "build", "-o", windowsDaemonBinPath, "./cmd/sdf")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			windowsDaemonBinErr = err
			windowsDaemonBinPath = string(out)
		}
	})
	if windowsDaemonBinErr != nil {
		t.Fatalf("build sdf: %v\n%s", windowsDaemonBinErr, windowsDaemonBinPath)
	}
	return windowsDaemonBinPath
}

func windowsFindModuleRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}

func windowsFreePort(t *testing.T) string {
	t.Helper()
	for {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, err := net.SplitHostPort(ln.Addr().String())
		_ = ln.Close()
		if err != nil {
			t.Fatal(err)
		}
		switch port {
		case "4317", "4318", "4320":
			continue
		default:
			return port
		}
	}
}

func windowsDaemonEnv(home string, extra ...string) []string {
	env := append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
	return append(env, extra...)
}

func windowsRunSDF(bin string, env []string, args ...string) (string, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func windowsWaitHealth(t *testing.T, port string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://127.0.0.1:" + port + "/health")
		if err != nil {
			last = err
			time.Sleep(50 * time.Millisecond)
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			last = readErr
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if resp.StatusCode == 200 && strings.TrimSpace(string(body)) == `{"status":"ok"}` {
			return
		}
		last = fmt.Errorf("status %d body %q", resp.StatusCode, body)
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("health on port %s never returned {\"status\":\"ok\"}: %v", port, last)
}

func windowsHealthOK(port string) bool {
	resp, err := http.Get("http://127.0.0.1:" + port + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return false
	}
	return resp.StatusCode == 200 && strings.TrimSpace(string(body)) == `{"status":"ok"}`
}

func windowsPIDAlive(pid int) bool {
	out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").CombinedOutput()
	if err != nil {
		return false
	}
	text := string(out)
	if strings.Contains(strings.ToLower(text), "no tasks") {
		return false
	}
	return strings.Contains(text, strconv.Itoa(pid))
}

func windowsCommandLine(t *testing.T, pid int) string {
	t.Helper()
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
		fmt.Sprintf("(Get-CimInstance -ClassName Win32_Process -Filter \"ProcessId=%d\").CommandLine", pid))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("command line for pid %d: %v\n%s", pid, err, out)
	}
	return strings.TrimSpace(string(out))
}

func windowsDaemonPID(t *testing.T, bin string, env []string) int {
	t.Helper()
	out, err := windowsRunSDF(bin, env, "status")
	if err != nil {
		t.Fatalf("status: %v\n%s", err, out)
	}
	const prefix = "status=running pid="
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, prefix)))
		if err != nil || n <= 0 {
			t.Fatalf("status pid: %s", out)
		}
		return n
	}
	t.Fatalf("status: %s", out)
	return 0
}

func windowsStopDaemon(bin string, env []string) {
	_, _ = windowsRunSDF(bin, env, "stop")
}

// TestWindowsDaemonStartStopStatusAndRestart is the Windows CI entry
// point for ticket 585. sdf start detaches the receiver, status reports
// it, a second start is refused, restart brings it back, and stop ends it.
func TestWindowsDaemonStartStopStatusAndRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	bin := windowsDaemonBinary(t)
	httpPort := windowsFreePort(t)
	env := windowsDaemonEnv(home, "SDF_LOG_MAX_BYTES=64", "SDF_LOG_MAX_FILES=3")

	if out, err := windowsRunSDF(bin, env, "install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}

	startOut, err := windowsRunSDF(bin, env, "start", "--port", httpPort, "--write-config")
	if err != nil {
		t.Fatalf("start: %v\n%s", err, startOut)
	}
	if !strings.Contains(startOut, "started sdf daemon") {
		t.Fatalf("start out: %s", startOut)
	}
	t.Cleanup(func() { windowsStopDaemon(bin, env) })

	pidPath := filepath.Join(home, ".sdf", "sdf.pid")
	if _, err := os.Stat(pidPath); err != nil {
		t.Fatalf("sdf.pid missing after start: %v", err)
	}

	windowsWaitHealth(t, httpPort)
	if !windowsHealthOK(httpPort) {
		t.Fatal("receiver stopped after sdf start returned")
	}

	statusOut, err := windowsRunSDF(bin, env, "status")
	if err != nil {
		t.Fatalf("status: %v\n%s", err, statusOut)
	}
	if !strings.Contains(statusOut, "status=running") {
		t.Fatalf("status: %s", statusOut)
	}

	againOut, err := windowsRunSDF(bin, env, "start", "--port", httpPort)
	if err == nil {
		t.Fatalf("second start should fail: %s", againOut)
	}
	if !strings.Contains(againOut, "already running") {
		t.Fatalf("second start: %s", againOut)
	}

	logPath := filepath.Join(home, ".sdf", "log", "sdf.log")
	errLog := filepath.Join(home, ".sdf", "log", "sdf-error.log")
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("sdf.log: %v", err)
	}
	if _, err := os.Stat(errLog); err != nil {
		t.Fatalf("sdf-error.log: %v", err)
	}
	body, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	rotated, _ := os.ReadFile(logPath + ".1")
	combined := string(body) + string(rotated)
	if !strings.Contains(combined, "listening") {
		t.Fatalf("log missing listen line: live=%q rotated=%q", body, rotated)
	}

	cfg := filepath.Join(home, ".sdf", "config", "serve.json")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), httpPort) {
		t.Fatalf("serve.json missing port: %s", raw)
	}
	if strings.Contains(string(raw), `"otlp_token"`) {
		t.Fatalf("serve.json must not persist raw otlp_token: %s", raw)
	}

	httpPort2 := windowsFreePort(t)
	restartOut, err := windowsRunSDF(bin, env, "restart", "--port", httpPort2)
	if err != nil {
		t.Fatalf("restart: %v\n%s", err, restartOut)
	}
	if !strings.Contains(restartOut, "stopped") || !strings.Contains(restartOut, "started") {
		t.Fatalf("restart out: %s", restartOut)
	}
	windowsWaitHealth(t, httpPort2)

	stopOut, err := windowsRunSDF(bin, env, "stop")
	if err != nil {
		t.Fatalf("stop: %v\n%s", err, stopOut)
	}
	if !strings.Contains(stopOut, "stopped") {
		t.Fatalf("stop out: %s", stopOut)
	}

	status2, stErr := windowsRunSDF(bin, env, "status")
	if stErr == nil {
		t.Fatalf("status after stop should be non-zero: %s", status2)
	}
	if !strings.Contains(status2, "status=stopped") {
		t.Fatalf("status after stop: %s", status2)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && windowsHealthOK(httpPort2) {
		time.Sleep(50 * time.Millisecond)
	}
	if windowsHealthOK(httpPort2) {
		t.Fatal("health still succeeded after sdf stop")
	}
}

func TestWindowsDaemonFlagsOverrideServeConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	bin := windowsDaemonBinary(t)
	filePort := windowsFreePort(t)
	flagPort := windowsFreePort(t)
	env := windowsDaemonEnv(home)

	if out, err := windowsRunSDF(bin, env, "install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	cfg := filepath.Join(home, ".sdf", "config", "serve.json")
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf("{\"port\": %s}\n", filePort)), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := windowsRunSDF(bin, env, "start", "--port", flagPort)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	t.Cleanup(func() { windowsStopDaemon(bin, env) })
	windowsWaitHealth(t, flagPort)
	if windowsHealthOK(filePort) {
		t.Fatalf("daemon listened on serve.json port %s; flags should override the file", filePort)
	}
}

func TestWindowsDaemonStopRefusesForeignPID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".sdf"), 0o755); err != nil {
		t.Fatal(err)
	}

	foreign := exec.Command("ping", "-t", "127.0.0.1")
	if err := foreign.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = foreign.Process.Kill()
		_, _ = foreign.Process.Wait()
	})
	pid := foreign.Process.Pid
	if err := os.WriteFile(filepath.Join(home, ".sdf", "sdf.pid"), []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	bin := windowsDaemonBinary(t)
	out, err := windowsRunSDF(bin, windowsDaemonEnv(home), "stop")
	if err == nil {
		t.Fatalf("stop should refuse foreign pid: %s", out)
	}
	if !strings.Contains(out, "not an sdf daemon") {
		t.Fatalf("stop out: %s", out)
	}
	if !windowsPIDAlive(pid) {
		t.Fatalf("foreign pid %d was killed", pid)
	}
	if _, err := os.Stat(filepath.Join(home, ".sdf", "sdf.pid")); err != nil {
		t.Fatalf("pid file should remain: %v", err)
	}
}

func TestWindowsDaemonConcurrentStartOnlyOneWins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	bin := windowsDaemonBinary(t)
	httpPort := windowsFreePort(t)
	env := windowsDaemonEnv(home)

	if out, err := windowsRunSDF(bin, env, "install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}

	const n = 4
	type result struct {
		out string
		err error
		idx int
	}
	ch := make(chan result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out, err := windowsRunSDF(bin, env, "start", "--port", httpPort)
			ch <- result{out: out, err: err, idx: i}
		}(i)
	}
	wg.Wait()
	close(ch)

	var winners int
	for r := range ch {
		if r.err == nil {
			winners++
			if !strings.Contains(r.out, "started sdf daemon") {
				t.Fatalf("winner %d out: %s", r.idx, r.out)
			}
			continue
		}
		if !strings.Contains(r.out, "already running") && !strings.Contains(r.out, "claim pid") && !strings.Contains(r.out, "still running") {
			t.Fatalf("loser %d: %v\n%s", r.idx, r.err, r.out)
		}
	}
	if winners != 1 {
		t.Fatalf("expected exactly one successful start, got %d", winners)
	}
	t.Cleanup(func() { windowsStopDaemon(bin, env) })
}

func TestWindowsDaemonChildExitFailsStart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	bin := windowsDaemonBinary(t)
	httpPort := windowsFreePort(t)
	env := windowsDaemonEnv(home)

	if out, err := windowsRunSDF(bin, env, "install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:"+httpPort)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	out, err := windowsRunSDF(bin, env, "start", "--port", httpPort)
	t.Cleanup(func() { windowsStopDaemon(bin, env) })
	if err == nil {
		t.Fatalf("start should fail when the child cannot listen: %s", out)
	}
	if !strings.Contains(out, "sdf.log") && !strings.Contains(strings.ToLower(out), "log") {
		t.Fatalf("start should point at the log: %s", out)
	}
}

func TestWindowsDaemonOmitsOTLPTokenFromChildArgv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	bin := windowsDaemonBinary(t)
	httpPort := windowsFreePort(t)
	env := windowsDaemonEnv(home)
	const secret = "windows-daemon-token-value"

	if out, err := windowsRunSDF(bin, env, "install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	out, err := windowsRunSDF(bin, env, "start", "--port", httpPort, "--otlp-token", secret)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	t.Cleanup(func() { windowsStopDaemon(bin, env) })
	windowsWaitHealth(t, httpPort)

	pid := windowsDaemonPID(t, bin, env)
	args := windowsCommandLine(t, pid)
	if strings.Contains(args, secret) || strings.Contains(args, "--otlp-token") {
		t.Fatalf("child command line leaked the token: %q", args)
	}
	if !strings.Contains(args, "__daemon") {
		t.Fatalf("child command line is not the daemon: %q", args)
	}
}

func TestWindowsDaemonStatusReportsStalePID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".sdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".sdf", "sdf.pid"), []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := windowsDaemonBinary(t)
	out, err := windowsRunSDF(bin, windowsDaemonEnv(home), "status")
	if err == nil {
		t.Fatalf("stale status should exit 1: %s", out)
	}
	if !strings.Contains(out, "status=stale") {
		t.Fatalf("status: %s", out)
	}
}

func TestWindowsDaemonStopWhenNotRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	bin := windowsDaemonBinary(t)
	out, err := windowsRunSDF(bin, windowsDaemonEnv(home), "stop")
	if err == nil {
		t.Fatalf("stop should exit 1 when nothing is running: %s", out)
	}
	if !strings.Contains(out, "not running") {
		t.Fatalf("stop: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".sdf")); !os.IsNotExist(err) {
		t.Fatalf("stop created ~/.sdf: %v", err)
	}
}
