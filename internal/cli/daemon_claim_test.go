//go:build unix

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
