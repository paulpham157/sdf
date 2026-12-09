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
