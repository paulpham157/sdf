package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/ledger"
)

// Package baseline for ledger and data-dir resolution. task and verify treat
// a non-empty SDF_LEDGER as an opt-in ledger, so the baseline is empty, the
// same as an unset variable. A path here would change those commands. audit
// then resolves ledger.DefaultPath under cliTestData, and a missing or
// relative XDG_DATA_HOME falls through to cliTestHome. A test that needs a
// particular ledger or data dir overrides these with t.Setenv, which restores
// this baseline when the test ends.
var (
	cliTestHome string
	cliTestData string

	// Absolute paths captured before the baseline is installed. Empty when
	// the variable was unset. USERPROFILE is the Windows home os.UserHomeDir
	// reads; on other systems it is rejected too when it was set.
	inheritedHome    string
	inheritedData    string
	inheritedProfile string
	inheritedLedger  string
	gotmpDir         string
)

func isolateCLILedger() {
	inheritedHome = captureEnv("HOME")
	inheritedData = captureEnv("XDG_DATA_HOME")
	inheritedProfile = captureEnv("USERPROFILE")
	inheritedLedger = captureEnv("SDF_LEDGER")
	gotmpDir = os.Getenv("GOTMPDIR")

	// Pin these before HOME moves. The go command defaults GOPATH to
	// $HOME/go, GOMODCACHE to $GOPATH/pkg/mod, and GOCACHE to
	// $HOME/.cache/go-build. A test that runs go would otherwise fill the
	// temporary home with a module cache (directories mode 0555), and
	// RemoveAll could not delete it. GOENV is the user go/env file, also
	// under the home. GOTELEMETRYDIR is not an environment variable the go
	// command reads, so it cannot be pinned; anything telemetry writes under
	// the temporary home is removed with that tree.
	pinGoBuildEnv()

	var err error
	cliTestHome, err = os.MkdirTemp("", "sdf-cli-home-")
	if err != nil {
		exitCleanup(fmt.Errorf("home dir: %w", err))
	}
	cliTestData, err = os.MkdirTemp("", "sdf-cli-data-")
	if err != nil {
		exitCleanup(fmt.Errorf("data dir: %w", err))
	}
	for _, kv := range []struct{ key, val string }{
		{"HOME", cliTestHome},
		{"USERPROFILE", cliTestHome},
		{"XDG_DATA_HOME", cliTestData},
		{"SDF_LEDGER", ""},
	} {
		if err := os.Setenv(kv.key, kv.val); err != nil {
			exitCleanup(fmt.Errorf("set %s: %w", kv.key, err))
		}
	}
	// These name a config location outside HOME, which a write test would
	// otherwise change for real.
	for _, key := range []string{"GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "CODEX_HOME", "GROK_HOME", "QWEN_HOME"} {
		if err := os.Unsetenv(key); err != nil {
			exitCleanup(fmt.Errorf("unset %s: %w", key, err))
		}
	}
}

// pinGoBuildEnv sets GOPATH, GOMODCACHE, GOCACHE, and GOENV to the paths
// the go command resolves against the inherited home.
func pinGoBuildEnv() {
	vals, err := goEnvJSON("GOPATH", "GOMODCACHE", "GOCACHE", "GOENV")
	if err != nil {
		vals = defaultGoBuildEnv()
	}
	for _, key := range []string{"GOPATH", "GOMODCACHE", "GOCACHE", "GOENV"} {
		v := vals[key]
		if v == "" {
			continue
		}
		if err := os.Setenv(key, v); err != nil {
			fmt.Fprintf(os.Stderr, "cli tests: set %s: %v\n", key, err)
			os.Exit(1)
		}
	}
}

func goEnvJSON(keys ...string) (map[string]string, error) {
	args := append([]string{"env", "-json"}, keys...)
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		return nil, err
	}
	var vals map[string]string
	if err := json.Unmarshal(out, &vals); err != nil {
		return nil, err
	}
	return vals, nil
}

// defaultGoBuildEnv is the go command's defaults for the home still in
// effect. Used when go env cannot be run.
func defaultGoBuildEnv() map[string]string {
	home := inheritedHome
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	out := map[string]string{}
	gopath := os.Getenv("GOPATH")
	if gopath == "" && home != "" {
		gopath = filepath.Join(home, "go")
	}
	if gopath != "" {
		out["GOPATH"] = gopath
		first, _, _ := strings.Cut(gopath, string(os.PathListSeparator))
		out["GOMODCACHE"] = filepath.Join(first, "pkg", "mod")
	}
	if v := os.Getenv("GOMODCACHE"); v != "" {
		out["GOMODCACHE"] = v
	}
	if v := os.Getenv("GOCACHE"); v != "" {
		out["GOCACHE"] = v
	} else if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		out["GOCACHE"] = filepath.Join(cache, "go-build")
	}
	if v := os.Getenv("GOENV"); v != "" {
		out["GOENV"] = v
	} else if config, err := os.UserConfigDir(); err == nil && config != "" {
		out["GOENV"] = filepath.Join(config, "go", "env")
	}
	return out
}

func exitCleanup(err error) {
	if cerr := cleanupCLILedger(); cerr != nil {
		fmt.Fprintf(os.Stderr, "cli tests: %v\n", cerr)
	}
	fmt.Fprintf(os.Stderr, "cli tests: %v\n", err)
	os.Exit(1)
}

func cleanupCLILedger() error {
	var errs []error
	for _, dir := range []string{cliTestHome, cliTestData} {
		if err := removeTree(dir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// removeTree chmods the tree user-writable, then deletes it. Module caches
// are mode 0555, which makes a plain RemoveAll fail.
func removeTree(root string) error {
	if root == "" {
		return nil
	}
	if _, err := os.Lstat(root); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	_ = chmodUserWrite(root)
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("remove %s: %w", root, err)
	}
	return nil
}

func chmodUserWrite(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			_ = os.Chmod(path, 0o755)
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		perm := info.Mode().Perm()
		if perm&0o200 == 0 {
			_ = os.Chmod(path, perm|0o200)
		}
		return nil
	})
}

// requireIsolatedLedger fails the test when the ledger path this process
// would resolve sits outside its temporary directories. run calls it before
// every command, so a test that points SDF_LEDGER, XDG_DATA_HOME, or HOME
// back at the developer cannot open that ledger.
func requireIsolatedLedger(t *testing.T) {
	t.Helper()
	p := os.Getenv("SDF_LEDGER")
	via := "SDF_LEDGER"
	if p == "" {
		var err error
		p, err = ledger.DefaultPath()
		if err != nil {
			t.Fatalf("ledger path: %v", err)
		}
		via = "default ledger path"
	}
	if ledgerPathIsolated(p) {
		return
	}
	t.Fatalf("%s %s is outside the test temp dirs (home %s, data %s)", via, p, cliTestHome, cliTestData)
}

// ledgerPathIsolated reports whether path is the package temp home or data
// dir, or a testing temporary directory. The developer HOME, XDG_DATA_HOME,
// and SDF_LEDGER captured at process start are never isolated, including
// when those variables were pointed at a directory inside the system temp
// dir. A file placed directly in the temp dir (SDF_LEDGER=/tmp/x.db) is not
// a test directory either.
func ledgerPathIsolated(path string) bool {
	abs, ok := absClean(path)
	if !ok {
		return false
	}
	if inheritedLedger != "" && abs == inheritedLedger {
		return false
	}
	if pathUnder(abs, cliTestHome) || pathUnder(abs, cliTestData) {
		return true
	}
	if tempInside(abs) {
		return true
	}
	return false
}

func tempInside(abs string) bool {
	for _, root := range tempRoots() {
		rootAbs, ok := absClean(root)
		if !ok || !pathUnder(abs, rootAbs) {
			continue
		}
		// A sentinel HOME, USERPROFILE, or XDG_DATA_HOME inside the temp dir
		// is still the developer location. Allow that temp root only when
		// the root itself sits inside the developer directory (TMPDIR under
		// HOME), so test directories created there stay usable.
		if underDeveloper(abs) && !underDeveloper(rootAbs) {
			return false
		}
		if tempPathOK(abs, rootAbs) {
			return true
		}
	}
	return false
}

func underDeveloper(path string) bool {
	for _, root := range []string{inheritedHome, inheritedData, inheritedProfile} {
		if pathUnder(path, root) {
			return true
		}
	}
	return false
}

func tempRoots() []string {
	roots := []string{os.TempDir()}
	if gotmpDir != "" {
		roots = append(roots, gotmpDir)
	}
	return roots
}

// tempPathOK is true when abs is a subdirectory of root or a file inside
// one. A file whose parent is root itself is not a directory testing created.
func tempPathOK(abs, root string) bool {
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." || rel == "" || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	first, rest, nested := strings.Cut(rel, string(os.PathSeparator))
	if first == "" || first == "." || first == ".." {
		return false
	}
	if nested && rest != "" {
		return true
	}
	info, err := os.Stat(abs)
	return err == nil && info.IsDir()
}

func captureEnv(key string) string {
	abs, ok := absClean(os.Getenv(key))
	if !ok {
		return ""
	}
	return abs
}

func absClean(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	return filepath.Clean(abs), true
}

func pathUnder(path, root string) bool {
	if root == "" || path == "" {
		return false
	}
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	if path == root {
		return true
	}
	sep := string(os.PathSeparator)
	if !strings.HasSuffix(root, sep) {
		root += sep
	}
	return strings.HasPrefix(path, root)
}

func TestCLILedgerStaysInTempDirs(t *testing.T) {
	if got := os.Getenv("SDF_LEDGER"); got != "" {
		t.Fatalf("SDF_LEDGER = %q, want the package baseline empty", got)
	}
	if os.Getenv("HOME") != cliTestHome || os.Getenv("USERPROFILE") != cliTestHome {
		t.Fatalf("HOME = %q USERPROFILE = %q, want %s", os.Getenv("HOME"), os.Getenv("USERPROFILE"), cliTestHome)
	}
	if os.Getenv("XDG_DATA_HOME") != cliTestData {
		t.Fatalf("XDG_DATA_HOME = %q, want %s", os.Getenv("XDG_DATA_HOME"), cliTestData)
	}
	for _, key := range []string{"GOPATH", "GOMODCACHE", "GOCACHE"} {
		v := os.Getenv(key)
		if v == "" || pathUnder(v, cliTestHome) {
			t.Fatalf("%s = %q, want it pinned outside %s", key, v, cliTestHome)
		}
	}
	p, err := ledger.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cliTestData, "sdf", "ledger.db")
	if p != want {
		t.Fatalf("DefaultPath() = %s, want %s", p, want)
	}
	if !ledgerPathIsolated(p) {
		t.Fatalf("default ledger %s is outside the test temp dirs", p)
	}

	own := filepath.Join(t.TempDir(), "ledger.db")
	if !ledgerPathIsolated(own) || !ledgerPathIsolated(t.TempDir()) {
		t.Fatalf("a testing.T temp dir was rejected: %s", own)
	}
	direct := filepath.Join(os.TempDir(), "x.db")
	if ledgerPathIsolated(direct) {
		t.Fatalf("ledger file %s sits directly in the temp dir and was accepted", direct)
	}
	if inheritedHome != "" {
		homeLedger := filepath.Join(inheritedHome, ".local", "share", "sdf", "ledger.db")
		if ledgerPathIsolated(homeLedger) {
			t.Fatalf("developer home ledger %s was accepted", homeLedger)
		}
	}
	if inheritedProfile != "" && inheritedProfile != inheritedHome {
		profileLedger := filepath.Join(inheritedProfile, ".local", "share", "sdf", "ledger.db")
		if ledgerPathIsolated(profileLedger) {
			t.Fatalf("developer profile ledger %s was accepted", profileLedger)
		}
	}
	if inheritedData != "" {
		dataLedger := filepath.Join(inheritedData, "sdf", "ledger.db")
		if ledgerPathIsolated(dataLedger) {
			t.Fatalf("developer data dir ledger %s was accepted", dataLedger)
		}
	}
	if inheritedLedger != "" && ledgerPathIsolated(inheritedLedger) {
		t.Fatalf("inherited SDF_LEDGER %s was accepted", inheritedLedger)
	}
}
