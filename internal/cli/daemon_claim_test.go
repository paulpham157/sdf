//go:build unix

package cli

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/sdfhome"
)

func TestClaimPIDFileExclusive(t *testing.T) {
	home := t.TempDir()
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
	if err := claimPIDFile(home); err != nil {
		t.Fatal(err)
	}
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(body)))
	if err != nil || pid != os.Getpid() {
		t.Fatalf("pid file=%q want this pid %d", body, os.Getpid())
	}
	err = claimPIDFile(home)
	if err == nil {
		t.Fatal("second claim should fail while first claimer is alive")
	}
	if !errors.Is(err, errDaemonRunning) {
		t.Fatalf("want errDaemonRunning, got %v", err)
	}
}

func TestClaimPIDFileReclaimsStale(t *testing.T) {
	home := t.TempDir()
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := claimPIDFile(home); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := strconv.Atoi(strings.TrimSpace(string(body))); got != os.Getpid() {
		t.Fatalf("got pid %d", got)
	}
}

func TestIsDaemonErrorLine(t *testing.T) {
	// The HTTP 500 request line contains "error" only through its status
	// text when something else logged it; the request line itself is
	// method, path, and the number. "500" does not match. A line that
	// already says error, fatal, or warning: does.
	if isDaemonErrorLine([]byte(`"POST" "/v1/logs" 500` + "\n")) {
		t.Fatal("bare 500 request line must not be classified as an error line")
	}
	for _, line := range []string{
		"sdf serve: store error\n",
		"fatal: listen\n",
		"warning: cannot take the lock file\n",
	} {
		if !isDaemonErrorLine([]byte(line)) {
			t.Fatalf("want error line: %q", line)
		}
	}
	if isDaemonErrorLine([]byte("OTLP/HTTP listening on http://127.0.0.1:4318 db=/tmp/t.sqlite\n")) {
		t.Fatal("listen line classified as an error")
	}
}

func TestArgsLookLikeOurDaemon(t *testing.T) {
	cases := []struct {
		args string
		ok   bool
	}{
		{"/Users/x/.sdf/bin/sdf __daemon --no-ui", true},
		{"sdf __daemon", true},
		{"/tmp/sdf start --no-ui", false},
		{"/usr/bin/vim file.go", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := argsLookLikeOurDaemon(tc.args); got != tc.ok {
			t.Fatalf("argsLookLikeOurDaemon(%q)=%v want %v", tc.args, got, tc.ok)
		}
	}
}

func TestReadDaemonStateForeignPID(t *testing.T) {
	home := t.TempDir()
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
	// This test process is alive but is not named sdf / __daemon.
	path := filepath.Join(home, ".sdf", "sdf.pid")
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := readDaemonState(home)
	if err != nil {
		t.Fatal(err)
	}
	if st.running || !st.foreign || !st.occupied {
		t.Fatalf("state=%+v want foreign occupied non-running", st)
	}
}

func TestWritePIDFileConcurrentRenames(t *testing.T) {
	home := t.TempDir()
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
	const n = 16
	var wg sync.WaitGroup
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(pid int) {
			defer wg.Done()
			for try := 0; try < 40; try++ {
				if err := writePIDFile(home, pid); err != nil {
					errCh <- err
					return
				}
			}
		}(1000 + i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent writePIDFile: %v", err)
	}
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strconv.Atoi(strings.TrimSpace(string(body))); err != nil {
		t.Fatalf("pid file=%q", body)
	}
}

func TestClaimPIDFileOneWinnerUnderRace(t *testing.T) {
	for round := 0; round < 40; round++ {
		home := t.TempDir()
		if err := sdfhome.EnsureLayout(home); err != nil {
			t.Fatal(err)
		}
		const n = 8
		var wg sync.WaitGroup
		wins := make(chan error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				wins <- claimPIDFile(home)
			}()
		}
		wg.Wait()
		close(wins)
		var ok, other int
		for err := range wins {
			if err == nil {
				ok++
				continue
			}
			if !errors.Is(err, errDaemonRunning) {
				t.Fatalf("round %d: %v", round, err)
			}
			other++
		}
		if ok != 1 || other != n-1 {
			t.Fatalf("round %d: winners=%d already-running=%d", round, ok, other)
		}
	}
}

func TestProcessAliveIsFalseForZombie(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	defer func() { _ = cmd.Wait() }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state := observedProcessState(pid)
		if strings.HasPrefix(state, "Z") {
			if processAlive(pid) {
				t.Fatalf("zombie pid %d counted alive", pid)
			}
			return
		}
		if state == "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("pid %d never showed zombie state", pid)
}

func observedProcessState(pid int) string {
	out, err := exec.Command("ps", "-o", "state=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func TestLockDaemonSlotExcludesUntilUnlock(t *testing.T) {
	home := t.TempDir()
	old := daemonLockWait
	daemonLockWait = 150 * time.Millisecond
	t.Cleanup(func() { daemonLockWait = old })

	unlock, err := lockDaemonSlot(home, true)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if _, err := lockDaemonSlot(home, true); !errors.Is(err, errDaemonSlotBusy) {
		t.Fatalf("second lock while held: want errDaemonSlotBusy, got %v", err)
	}
	if waited := time.Since(began); waited < daemonLockWait {
		t.Fatalf("second lock gave up after %v, before daemonLockWait %v", waited, daemonLockWait)
	}
	unlock()
	unlock2, err := lockDaemonSlot(home, true)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock2()

	path, err := daemonLockPath(home)
	if err != nil {
		t.Fatal(err)
	}
	pidPath, _ := sdfhome.PIDPath(home)
	if path != pidPath+".lock" {
		t.Fatalf("lock path %s, want %s.lock", path, pidPath)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("lock file must stay after unlock: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("lock file mode %o, want 600", perm)
	}
}

func TestLockDaemonSlotWaitsForRelease(t *testing.T) {
	home := t.TempDir()
	unlock, err := lockDaemonSlot(home, true)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		unlock2, err := lockDaemonSlot(home, true)
		if err == nil {
			unlock2()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("second lock returned while the first was held: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second lock still waiting after release")
	}
}

func TestLockDaemonSlotWithoutSDFHome(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".sdf")
	if _, err := lockDaemonSlot(home, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("without mkdir on a missing ~/.sdf: want fs.ErrNotExist, got %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("lock without mkdir created ~/.sdf: %v", err)
	}
	unlock, err := lockDaemonSlot(home, true)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, err := os.Stat(filepath.Join(root, "sdf.pid.lock")); err != nil {
		t.Fatal(err)
	}
}
