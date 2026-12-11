package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

var undoLine = regexp.MustCompile(`(?m)^backup set (\S+); undo with: sdf rollback (\S+)$`)

// printedSet is the one backup set a command named on stdout.
func printedSet(t *testing.T, stdout string) backup.SetID {
	t.Helper()
	m := undoLine.FindAllStringSubmatch(stdout, -1)
	if len(m) != 1 || m[0][1] != m[0][2] {
		t.Fatalf("want one backup set line, got:\n%s", stdout)
	}
	return backup.SetID(m[0][1])
}

func journalAt(t *testing.T, home string) backup.Journal {
	t.Helper()
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		t.Fatal(err)
	}
	return backup.Open(dir)
}

func setsAt(t *testing.T, home string) []backup.Set {
	t.Helper()
	sets, err := journalAt(t, home).Sets()
	if err != nil {
		t.Fatal(err)
	}
	return sets
}

func rollBack(t *testing.T, home string, id backup.SetID) {
	t.Helper()
	if _, err := journalAt(t, home).Rollback(id, backup.RollbackOptions{Command: "rollback " + string(id)}); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBackupSetRecordsInitWriteAndPrintsTheUndo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GROK_HOME", "")
	grok := filepath.Join(home, ".grok")
	config := filepath.Join(grok, "config.toml")
	original := "model = \"keep\"\n"
	writeFile(t, config, original)

	out := run(t, "init", "grok", "--write")
	if out.code != 0 {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	id := printedSet(t, out.stdout)
	sets := setsAt(t, home)
	if len(sets) != 1 || sets[0].ID != id || sets[0].Command != "init grok --write" {
		t.Fatalf("sets %+v", sets)
	}

	for _, args := range [][]string{{"init", "grok", "--write"}, {"init", "grok"}} {
		again := run(t, args...)
		if again.code != 0 || undoLine.MatchString(again.stdout) {
			t.Fatalf("%v: %d %s %s", args, again.code, again.stdout, again.stderr)
		}
	}
	if got := len(setsAt(t, home)); got != 1 {
		t.Fatalf("%d sets after a no-op write and a print", got)
	}

	rollBack(t, home, id)
	if got := mustRead(t, config); got != original {
		t.Fatalf("config.toml %q", got)
	}
	entries, err := os.ReadDir(grok)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" {
		t.Fatalf("%s holds %v", grok, entries)
	}
}

func TestBackupSetPutsBackTheGlobalGitConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	gitconfig := filepath.Join(home, ".gitconfig")
	original := "[user]\n\tname = keep\n"
	writeFile(t, gitconfig, original)

	out := run(t, "init", "--git-template", "--set-template-dir")
	if out.code != 0 {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	if !strings.Contains(mustRead(t, gitconfig), "templateDir") {
		t.Fatal(mustRead(t, gitconfig))
	}
	rollBack(t, home, printedSet(t, out.stdout))
	if got := mustRead(t, gitconfig); got != original {
		t.Fatalf(".gitconfig %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".sdf", "git-template")); !os.IsNotExist(err) {
		t.Fatal("the template sdf created is still there", err)
	}
}

// sdf start writes serve.json before it looks at the pid file. A live pid
// that is not an sdf daemon stops it there, so no daemon is spawned.
func TestBackupSetRecordsServeConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sdf start is not supported on Windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := sdfhome.ServeConfigPath(home)
	if err != nil {
		t.Fatal(err)
	}
	original := "{\"port\": 4999}\n"
	writeFile(t, cfg, original)
	pidPath, err := sdfhome.PIDPath(home)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, pidPath, strconv.Itoa(os.Getpid())+"\n")

	out := run(t, "start", "--port", "5999", "--write-config")
	if out.code != 1 || !strings.Contains(out.stderr, "not an sdf daemon") || !strings.Contains(out.stdout, "wrote "+cfg) {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	if !strings.Contains(mustRead(t, cfg), "5999") {
		t.Fatal(mustRead(t, cfg))
	}
	id := printedSet(t, out.stdout)
	if sets := setsAt(t, home); len(sets) != 1 || sets[0].Command != "start --port 5999 --write-config" {
		t.Fatalf("sets %+v", sets)
	}
	rollBack(t, home, id)
	if got := mustRead(t, cfg); got != original {
		t.Fatalf("serve.json %q", got)
	}
}

func TestBackupSetRecordsPrices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"vendor/priced","pricing":{"prompt":"0.000001","completion":"0.000002"}}]}`))
	}))
	defer server.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)

	t.Run("out", func(t *testing.T) {
		outPath := filepath.Join(t.TempDir(), "prices.json")
		original := "{\"old\": true}\n"
		writeFile(t, outPath, original)
		out := run(t, "prices", "refresh", "--url", server.URL, "--out", outPath)
		if out.code != 0 || !strings.Contains(mustRead(t, outPath), "0.000001") {
			t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
		}
		rollBack(t, home, printedSet(t, out.stdout))
		if got := mustRead(t, outPath); got != original {
			t.Fatalf("prices.json %q", got)
		}
	})

	t.Run("cache", func(t *testing.T) {
		cache := filepath.Join(t.TempDir(), "cache")
		t.Setenv("SDF_PRICE_CACHE", cache)
		out := run(t, "prices", "refresh", "--url", server.URL)
		if out.code != 0 {
			t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
		}
		catalog := filepath.Join(cache, "openrouter-models.json")
		if _, err := os.Stat(catalog); err != nil {
			t.Fatal(err)
		}
		rollBack(t, home, printedSet(t, out.stdout))
		if _, err := os.Stat(cache); !os.IsNotExist(err) {
			t.Fatal("the cache sdf created is still there", err)
		}
	})
}
