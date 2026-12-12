package cli_test

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/store"
)

// A missing database reads as an empty store and exits 0, as
// docs/outcomes.md says; stderr names the absolute path that was looked at
// and how to point at the right one. Nothing is created.
func TestSummaryOfAMissingDatabaseSaysWhereItLooked(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_DB", "")
	out := run(t, "summary")
	want := filepath.Join(home, ".sdf", "data", "sdf-telemetry.sqlite")
	if out.code != 0 || out.stdout != "No telemetry sessions in the store.\n" || !strings.Contains(out.stderr, "no database at "+want+" yet") || !strings.Contains(out.stderr, "--db PATH") || !strings.Contains(out.stderr, "SDF_DB") || !strings.Contains(out.stderr, "db=") || !strings.Contains(out.stderr, "~/.sdf/data/sdf-telemetry.sqlite") || !strings.Contains(out.stderr, "current directory") {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	if strings.Contains(out.stderr, "directory it was started from") {
		t.Fatalf("hint still says serve writes the cwd file: %q", out.stderr)
	}
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Fatalf("sdf summary created %s", want)
	}

	explicit := filepath.Join(dir, "other.sqlite")
	out = run(t, "summary", "--json", "--db", "other.sqlite")
	if out.code != 0 || strings.Contains(out.stdout, "no database") || !strings.Contains(out.stderr, "no database at "+explicit+" yet (from --db)") {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	if _, err := os.Stat(explicit); !os.IsNotExist(err) {
		t.Fatalf("sdf summary created %s", explicit)
	}
}

// An existing database gets no hint.
func TestSummaryOfAnExistingDatabaseHasNoHint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "here.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	out := run(t, "summary", "--db", path)
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
}

func TestStoreErrorsNameTheAbsolutePath(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the test user cannot write")
	}
	dir := t.TempDir()
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	t.Chdir(ro)
	want := filepath.Join(ro, "sdf-telemetry.sqlite")
	// serve defaults to ~/.sdf/data; point --db at the read-only dir so Open fails.
	out := run(t, "serve", "--port", "0", "--grpc-port", "0", "--no-ui", "--db", want)
	if out.code != 1 || !strings.Contains(out.stderr, "database "+want) || !strings.Contains(out.stderr, "writable") {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
	t.Setenv("SDF_DB", want)
	out = run(t, "decision", "add", "--id", "d1", "--statement", "s", "--status", "hypothesis")
	if out.code != 1 || !strings.Contains(out.stderr, "database "+want) {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
}

func TestServeDefaultDBIsUnderSDFHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	httpAddr := freeLoopback(t)
	grpcAddr := freeLoopback(t)
	_, httpPort, err := net.SplitHostPort(httpAddr)
	if err != nil {
		t.Fatal(err)
	}
	_, grpcPort, err := net.SplitHostPort(grpcAddr)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- run(t, "serve", "--no-ui", "--port", httpPort, "--grpc-port", grpcPort).code
	}()
	t.Cleanup(func() { stopServe(t, done) })
	base := "http://" + httpAddr
	if err := waitForServe(base+"/health", done); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".sdf", "data", "sdf-telemetry.sqlite")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("default db missing: %v", err)
	}
}
