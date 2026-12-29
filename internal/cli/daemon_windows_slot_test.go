//go:build windows

package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/sdfhome"
)

func TestWindowsClaimPIDFileExclusive(t *testing.T) {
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

func TestWindowsLockDaemonSlotExcludesUntilUnlock(t *testing.T) {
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
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("lock file must stay after unlock: %v", err)
	}
}

func TestWindowsLockDaemonSlotWithoutSDFHome(t *testing.T) {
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

func TestWindowsReadDaemonStateForeignPID(t *testing.T) {
	home := t.TempDir()
	if err := sdfhome.EnsureLayout(home); err != nil {
		t.Fatal(err)
	}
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
