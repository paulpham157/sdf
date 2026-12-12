//go:build unix

package cli_test

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	daemonBinOnce sync.Once
	daemonBinPath string
	daemonBinErr  error
)

func daemonBinary(t *testing.T) string {
	t.Helper()
	daemonBinOnce.Do(func() {
		root, err := findModuleRoot()
		if err != nil {
			daemonBinErr = err
			return
		}
		dir, err := os.MkdirTemp("", "sdf-daemon-bin-*")
		if err != nil {
			daemonBinErr = err
			return
		}
		daemonBinPath = filepath.Join(dir, "sdf")
		cmd := exec.Command("go", "build", "-o", daemonBinPath, "./cmd/sdf")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			daemonBinErr = err
			daemonBinPath = string(out)
		}
	})
	if daemonBinErr != nil {
		t.Fatalf("build sdf: %v\n%s", daemonBinErr, daemonBinPath)
	}
	return daemonBinPath
}

func findModuleRoot() (string, error) {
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

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestInstallCreatesHomeAndCopiesBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := filepath.Join(home, ".config", "sdf")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "otlp-token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := daemonBinary(t)
	cmd := exec.Command(bin, "install")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	text := string(out)
	if !strings.Contains(text, "installed") || !strings.Contains(text, "export PATH=") {
		t.Fatal(text)
	}
	if _, err := os.Stat(filepath.Join(home, ".sdf", "bin", "sdf")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".sdf", "otlp-token")); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"bin", "config", "log", "data"} {
		if st, err := os.Stat(filepath.Join(home, ".sdf", sub)); err != nil || !st.IsDir() {
			t.Fatalf("%s: %v", sub, err)
		}
	}
}

func TestDaemonStartStopStatusAndSecondStart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := daemonBinary(t)
	httpPort := freePort(t)
	grpcPort := freePort(t)
	uiPort := freePort(t)
	env := append(os.Environ(), "HOME="+home, "SDF_LOG_MAX_BYTES=64", "SDF_LOG_MAX_FILES=3")

	install := exec.Command(bin, "install")
	install.Env = env
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}

	start := exec.Command(bin, "start",
		"--no-ui",
		"--port", httpPort,
		"--grpc-port", grpcPort,
		"--ui-addr", "127.0.0.1:"+uiPort,
		"--write-config",
	)
	start.Env = env
	out, err := start.CombinedOutput()
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "started sdf daemon") {
		t.Fatalf("start out: %s", out)
	}
	t.Cleanup(func() {
		stop := exec.Command(bin, "stop")
		stop.Env = env
		_ = stop.Run()
	})

	deadline := time.Now().Add(5 * time.Second)
	var healthOK bool
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://127.0.0.1:" + httpPort + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				healthOK = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !healthOK {
		logBody, _ := os.ReadFile(filepath.Join(home, ".sdf", "log", "sdf.log"))
		t.Fatalf("health never came up; log=%s", logBody)
	}

	status := exec.Command(bin, "status")
	status.Env = env
	stOut, err := status.CombinedOutput()
	if err != nil {
		t.Fatalf("status: %v\n%s", err, stOut)
	}
	if !strings.Contains(string(stOut), "status=running") {
		t.Fatalf("status: %s", stOut)
	}

	again := exec.Command(bin, "start", "--no-ui", "--port", httpPort, "--grpc-port", grpcPort)
	again.Env = env
	againOut, err := again.CombinedOutput()
	if err == nil {
		t.Fatalf("second start should fail: %s", againOut)
	}
	if !strings.Contains(string(againOut), "already running") {
		t.Fatalf("second start: %s", againOut)
	}

	logPath := filepath.Join(home, ".sdf", "log", "sdf.log")
	body, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	rotated, _ := os.ReadFile(logPath + ".1")
	combined := string(body) + string(rotated)
	if !strings.Contains(combined, "listening") {
		t.Fatalf("log missing listen line: live=%q rotated=%q", body, rotated)
	}
	// The health poll above is an OTLP request. Its line must share the
	// rotate tee with the listen lines, not os.Stderr (which start discards).
	if !strings.Contains(combined, `"GET" "/health" 200`) {
		t.Fatalf("log missing request line: live=%q rotated=%q", body, rotated)
	}
	if len(rotated) == 0 && !strings.Contains(string(body), "OTLP/") {
		t.Fatalf("expected process log content, got %q", body)
	}
	// SDF_LOG_MAX_BYTES=64 should force at least one backup once listen lines land.
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated backup %s.1 with tiny max bytes: %v (live=%q)", logPath, err, body)
	}

	cfg := filepath.Join(home, ".sdf", "config", "serve.json")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), httpPort) {
		t.Fatalf("serve.json missing port: %s", raw)
	}
	if info, err := os.Stat(cfg); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("serve.json mode=%o want 0600", info.Mode().Perm())
	}
	if strings.Contains(string(raw), `"otlp_token"`) {
		t.Fatalf("serve.json must not persist raw otlp_token: %s", raw)
	}

	stop := exec.Command(bin, "stop")
	stop.Env = env
	stopOut, err := stop.CombinedOutput()
	if err != nil {
		t.Fatalf("stop: %v\n%s", err, stopOut)
	}
	if !strings.Contains(string(stopOut), "stopped") {
		t.Fatalf("stop out: %s", stopOut)
	}

	status2 := exec.Command(bin, "status")
	status2.Env = env
	st2, stErr := status2.CombinedOutput()
	if stErr == nil {
		t.Fatalf("status after stop should be non-zero: %s", st2)
	}
	if !strings.Contains(string(st2), "status=stopped") {
		t.Fatalf("status after stop: %s", st2)
	}
}

func TestDaemonConcurrentStartOnlyOneWins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := daemonBinary(t)
	httpPort := freePort(t)
	grpcPort := freePort(t)
	uiPort := freePort(t)
	env := append(os.Environ(), "HOME="+home)

	install := exec.Command(bin, "install")
	install.Env = env
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}

	const n = 8
	type result struct {
		out []byte
		err error
		idx int
	}
	ch := make(chan result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := exec.Command(bin, "start",
				"--no-ui",
				"--port", httpPort,
				"--grpc-port", grpcPort,
				"--ui-addr", "127.0.0.1:"+uiPort,
			)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			ch <- result{out: out, err: err, idx: i}
		}(i)
	}
	wg.Wait()
	close(ch)

	var winners int
	for r := range ch {
		if r.err == nil {
			winners++
			if !strings.Contains(string(r.out), "started sdf daemon") {
				t.Fatalf("winner %d out: %s", r.idx, r.out)
			}
			continue
		}
		text := string(r.out)
		if !strings.Contains(text, "already running") && !strings.Contains(text, "claim pid") {
			t.Fatalf("loser %d: %v\n%s", r.idx, r.err, text)
		}
	}
	if winners != 1 {
		t.Fatalf("expected exactly one successful start, got %d", winners)
	}
	t.Cleanup(func() {
		stop := exec.Command(bin, "stop")
		stop.Env = env
		_ = stop.Run()
	})
}

func TestDaemonRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := daemonBinary(t)
	httpPort := freePort(t)
	grpcPort := freePort(t)
	uiPort := freePort(t)
	env := append(os.Environ(), "HOME="+home)

	install := exec.Command(bin, "install")
	install.Env = env
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}

	start := exec.Command(bin, "start",
		"--no-ui",
		"--port", httpPort,
		"--grpc-port", grpcPort,
		"--ui-addr", "127.0.0.1:"+uiPort,
	)
	start.Env = env
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		stop := exec.Command(bin, "stop")
		stop.Env = env
		_ = stop.Run()
	})

	httpPort2 := freePort(t)
	grpcPort2 := freePort(t)
	uiPort2 := freePort(t)
	restart := exec.Command(bin, "restart",
		"--no-ui",
		"--port", httpPort2,
		"--grpc-port", grpcPort2,
		"--ui-addr", "127.0.0.1:"+uiPort2,
	)
	restart.Env = env
	out, err := restart.CombinedOutput()
	if err != nil {
		t.Fatalf("restart: %v\n%s", err, out)
	}
	text := string(out)
	if !strings.Contains(text, "stopped") || !strings.Contains(text, "started") {
		t.Fatalf("restart out: %s", text)
	}

	deadline := time.Now().Add(5 * time.Second)
	var healthOK bool
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://127.0.0.1:" + httpPort2 + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				healthOK = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !healthOK {
		t.Fatal("health on restarted port never came up")
	}
}

func TestRestartWriteConfigKeepsDaemonWhenJournalIsNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a 0500 directory")
	}
	home := t.TempDir()
	bin := daemonBinary(t)
	httpPort := freeDaemonPort(t)
	grpcPort := freeDaemonPort(t)
	uiPort := freeDaemonPort(t)
	env := append(os.Environ(), "HOME="+home)
	runBin := func(args ...string) ([]byte, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		return cmd.CombinedOutput()
	}

	if out, err := runBin("install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if out, err := runBin("start",
		"--no-ui",
		"--port", httpPort,
		"--grpc-port", grpcPort,
		"--ui-addr", "127.0.0.1:"+uiPort,
		"--write-config",
	); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	backups := filepath.Join(home, ".sdf", "backups")
	t.Cleanup(func() {
		_ = os.Chmod(backups, 0o700)
		stop := exec.Command(bin, "stop")
		stop.Env = env
		_ = stop.Run()
	})

	cfg := filepath.Join(home, ".sdf", "config", "serve.json")
	before, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pid := daemonPID(t, bin, env)
	if err := os.Chmod(backups, 0o500); err != nil {
		t.Fatal(err)
	}

	out, err := runBin("restart",
		"--no-ui",
		"--port", freeDaemonPort(t),
		"--grpc-port", freeDaemonPort(t),
		"--ui-addr", "127.0.0.1:"+freeDaemonPort(t),
		"--write-config",
	)
	if err == nil {
		t.Fatalf("restart should fail when the journal cannot be written: %s", out)
	}
	if !strings.Contains(string(out), "permission denied") {
		t.Fatalf("restart out: %s", out)
	}
	after, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("serve.json changed:\nbefore %s\nafter  %s", before, after)
	}
	if got := daemonPID(t, bin, env); got != pid {
		t.Fatalf("daemon pid %d, want %d still running\n%s", got, pid, out)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("old daemon pid %d is not running: %v", pid, err)
	}
}

// TestRestartWithoutWriteConfigMakesLayoutOnEmptyHome covers sdf restart
// with no --write-config on a home that has no ~/.sdf. Restart creates the
// layout before it starts, the same way start does, and then the daemon is
// running.
func TestRestartWithoutWriteConfigMakesLayoutOnEmptyHome(t *testing.T) {
	home := t.TempDir()
	bin := daemonBinary(t)
	httpPort := freeDaemonPort(t)
	grpcPort := freeDaemonPort(t)
	uiPort := freeDaemonPort(t)
	env := append(os.Environ(), "HOME="+home)
	runBin := func(args ...string) ([]byte, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		return cmd.CombinedOutput()
	}

	if _, err := os.Stat(filepath.Join(home, ".sdf")); !os.IsNotExist(err) {
		t.Fatalf("~/.sdf already present: %v", err)
	}
	out, err := runBin("restart",
		"--no-ui",
		"--port", httpPort,
		"--grpc-port", grpcPort,
		"--ui-addr", "127.0.0.1:"+uiPort,
	)
	t.Cleanup(func() {
		stop := exec.Command(bin, "stop")
		stop.Env = env
		_ = stop.Run()
	})
	if err != nil {
		t.Fatalf("restart: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "started sdf daemon") {
		t.Fatalf("restart out: %s", out)
	}
	pid := daemonPID(t, bin, env)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("daemon pid %d is not running: %v", pid, err)
	}
	for _, name := range []string{"bin", "config", "log", "data"} {
		info, err := os.Stat(filepath.Join(home, ".sdf", name))
		if err != nil || !info.IsDir() {
			t.Fatalf("~/.sdf/%s: %v", name, err)
		}
	}
}

// TestRestartWriteConfigRefusesForeignPIDBeforeWriting covers a refused
// sdf restart --write-config when the pid file names a live process that is
// not sdf. The refusal comes before any write: serve.json is unchanged, the
// journal gains no set, and the foreign process is not signalled.
func TestRestartWriteConfigRefusesForeignPIDBeforeWriting(t *testing.T) {
	home := t.TempDir()
	bin := daemonBinary(t)
	httpPort := freeDaemonPort(t)
	grpcPort := freeDaemonPort(t)
	uiPort := freeDaemonPort(t)
	env := append(os.Environ(), "HOME="+home)
	runBin := func(args ...string) ([]byte, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		return cmd.CombinedOutput()
	}

	if out, err := runBin("install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if out, err := runBin("start",
		"--no-ui",
		"--port", httpPort,
		"--grpc-port", grpcPort,
		"--ui-addr", "127.0.0.1:"+uiPort,
		"--write-config",
	); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	if out, err := runBin("stop"); err != nil {
		t.Fatalf("stop: %v\n%s", err, out)
	}

	sleepCmd := exec.Command("sleep", "300")
	if err := sleepCmd.Start(); err != nil {
		t.Fatal(err)
	}
	foreign := sleepCmd.Process.Pid
	t.Cleanup(func() {
		_ = sleepCmd.Process.Kill()
		_, _ = sleepCmd.Process.Wait()
	})
	pidPath := filepath.Join(home, ".sdf", "sdf.pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(foreign)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := filepath.Join(home, ".sdf", "config", "serve.json")
	before, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	setsBefore := backupSetNames(t, filepath.Join(home, ".sdf", "backups"))

	out, err := runBin("restart",
		"--no-ui",
		"--port", freeDaemonPort(t),
		"--grpc-port", grpcPort,
		"--ui-addr", "127.0.0.1:"+uiPort,
		"--write-config",
	)
	if err == nil {
		t.Fatalf("restart should refuse a foreign pid: %s", out)
	}
	if !strings.Contains(string(out), "not an sdf daemon") {
		t.Fatalf("restart out: %s", out)
	}
	if strings.Contains(string(out), "wrote ") || strings.Contains(string(out), "backup set ") {
		t.Fatalf("restart wrote before refusing:\n%s", out)
	}
	after, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("serve.json changed:\nbefore %s\nafter  %s", before, after)
	}
	setsAfter := backupSetNames(t, filepath.Join(home, ".sdf", "backups"))
	if !sameNames(setsBefore, setsAfter) {
		t.Fatalf("backup sets %v, want %v", setsAfter, setsBefore)
	}
	if err := syscall.Kill(foreign, 0); err != nil {
		t.Fatalf("foreign pid %d was signalled: %v", foreign, err)
	}
	body, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(body)) != strconv.Itoa(foreign) {
		t.Fatalf("pid file changed to %q", body)
	}
}

func backupSetNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var names []string
	for _, ent := range entries {
		if ent.IsDir() {
			names = append(names, ent.Name())
		}
	}
	return names
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func freeDaemonPort(t *testing.T) string {
	t.Helper()
	for {
		port := freePort(t)
		switch port {
		case "4317", "4318", "4320":
			continue
		default:
			return port
		}
	}
}

func daemonPID(t *testing.T, bin string, env []string) int {
	t.Helper()
	cmd := exec.Command(bin, "status")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("status: %v\n%s", err, out)
	}
	const prefix = "status=running pid="
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(line, prefix))
		if err != nil || n <= 0 {
			t.Fatalf("status pid: %s", out)
		}
		return n
	}
	t.Fatalf("status: %s", out)
	return 0
}

func TestStopRefusesForeignPID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".sdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Point the pid file at this test process (not an sdf __daemon).
	if err := os.WriteFile(filepath.Join(home, ".sdf", "sdf.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := daemonBinary(t)
	cmd := exec.Command(bin, "stop")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("stop should refuse foreign pid: %s", out)
	}
	if !strings.Contains(string(out), "not an sdf daemon") {
		t.Fatalf("stop out: %s", out)
	}
	// Process must still be alive (us); pid file left alone.
	if _, err := os.Stat(filepath.Join(home, ".sdf", "sdf.pid")); err != nil {
		t.Fatalf("pid file should remain: %v", err)
	}
}

func TestStatusReportsStalePID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".sdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".sdf", "sdf.pid"), []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := run(t, "status")
	if out.code != 1 || !strings.Contains(out.stdout, "status=stale") {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
}

func TestStopWhenNotRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	out := run(t, "stop")
	if out.code != 1 || !strings.Contains(out.stderr, "not running") {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	// stop takes the daemon slot lock only when ~/.sdf exists; it does not
	// create ~/.sdf or ~/.sdf/sdf.pid.lock to report that nothing runs.
	if _, err := os.Stat(filepath.Join(home, ".sdf")); !os.IsNotExist(err) {
		t.Fatalf("stop created ~/.sdf: %v", err)
	}
}

func TestServeDefaultDBUsesSDFHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	out := run(t, "serve", "--help")
	if out.code != 0 || !strings.Contains(out.stdout, "~/.sdf/data/sdf-telemetry.sqlite") {
		t.Fatalf("%d %q", out.code, out.stdout)
	}
}
