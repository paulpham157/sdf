//go:build unix

package backup_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/paulpham157/sdf/internal/backup"
)

func TestJournalPermissionsIgnoreTheUmask(t *testing.T) {
	j, home := newJournal(t)
	if err := os.Mkdir(filepath.Dir(j.Dir()), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, "config.toml")
	writeFile(t, cfg, "orig\n", 0o644)
	old := syscall.Umask(0o277)
	t.Cleanup(func() { syscall.Umask(old) })

	run := j.Begin("umask")
	write(t, run, cfg, "sdf\n")
	id := closeRun(t, run)
	syscall.Umask(old)

	set := filepath.Join(j.Dir(), string(id))
	for _, dir := range []string{j.Dir(), set, filepath.Join(set, "files")} {
		wantMode(t, dir, 0o700)
	}
	wantMode(t, filepath.Join(set, "set.json"), 0o600)
	wantMode(t, setByID(t, j, id).Files[0].Backup, 0o600)
	wantMode(t, cfg, 0o644)
}

func TestWriteRefusesWhenTheJournalIsNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a 0500 directory")
	}
	j, home := newJournal(t)
	if err := os.MkdirAll(j.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(j.Dir(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(j.Dir(), 0o700) })
	cfg := filepath.Join(home, ".grok", "config.toml")
	writeFile(t, cfg, "model = \"x\"\n", 0o600)
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")

	run := j.Begin("refuse")
	_, err := run.Write(backup.Write{Path: cfg, Body: []byte("model = \"sdf\"\n")})
	if err == nil || !strings.Contains(err.Error(), cfg) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("err = %v, want a refusal that names %s and the reason", err, cfg)
	}
	if _, err := run.Write(backup.Write{Path: hook, Body: []byte("{}\n")}); err == nil {
		t.Fatal("created a file without a backup set")
	}
	wantBody(t, cfg, "model = \"x\"\n")
	wantGone(t, filepath.Dir(hook))
	if n := len(sets(t, j)); n != 0 {
		t.Fatalf("%d sets, want none", n)
	}
}

func TestWriteRefusesAReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a 0400 file for writing")
	}
	j, home := newJournal(t)
	for _, mode := range []os.FileMode{0o444, 0o400} {
		prices := filepath.Join(home, fmt.Sprintf("prices-%04o.json", mode))
		writeFile(t, prices, "old\n", mode)

		run := j.Begin("read-only")
		_, err := run.Write(backup.Write{Path: prices, Body: []byte("new\n"), Mode: 0o644})
		if err == nil || !strings.Contains(err.Error(), prices) || !strings.Contains(err.Error(), "read-only") || !strings.Contains(err.Error(), "it was not changed") {
			t.Fatalf("mode %04o: err = %v, want a read-only refusal that names %s", mode, err, prices)
		}
		wantBody(t, prices, "old\n")
		wantMode(t, prices, mode)
		if id, err := run.Close(); err != nil || id != "" {
			t.Fatalf("mode %04o: close = %q, %v, want no set", mode, id, err)
		}
		if got := sets(t, j); len(got) != 0 {
			t.Fatalf("mode %04o: sets = %+v, want none", mode, got)
		}
	}
}

func TestRollbackRefusesAFileMadeReadOnlyAndChangesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a 0400 file for writing")
	}
	j, home := newJournal(t)
	a, b := filepath.Join(home, "a.toml"), filepath.Join(home, "b.toml")
	writeFile(t, a, "a1\n", 0o644)
	writeFile(t, b, "b1\n", 0o644)
	run := j.Begin("write")
	write(t, run, a, "a2\n")
	write(t, run, b, "b2\n")
	id := closeRun(t, run)
	if err := os.Chmod(b, 0o444); err != nil {
		t.Fatal(err)
	}

	_, err := j.Rollback(id, backup.RollbackOptions{})
	if err == nil || !strings.Contains(err.Error(), b) || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("err = %v, want a refusal that names %s", err, b)
	}
	wantBody(t, a, "a2\n")
	wantBody(t, b, "b2\n")
	if s := setByID(t, j, id); s.State != backup.StateComplete {
		t.Fatalf("set is %s, want complete", s.State)
	}
}

func TestWriteUmaskGivesANewFileTheModeOsWriteFileGives(t *testing.T) {
	j, home := newJournal(t)
	existing := filepath.Join(home, "existing.json")
	writeFile(t, existing, "old\n", 0o644)
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })

	masked := filepath.Join(home, "cache", "prices.json")
	pinned := filepath.Join(home, "cache", "settings.json")
	run := j.Begin("umask")
	for _, w := range []backup.Write{
		{Path: masked, Body: []byte("{}\n"), Mode: 0o644, Umask: true, DirMode: 0o755},
		{Path: pinned, Body: []byte("{}\n"), Mode: 0o644},
		{Path: existing, Body: []byte("new\n"), Mode: 0o644, Umask: true},
	} {
		if _, err := run.Write(w); err != nil {
			t.Fatal(err)
		}
	}
	id := closeRun(t, run)
	wantMode(t, masked, 0o600)
	wantMode(t, pinned, 0o644)
	wantMode(t, existing, 0o644)
	entries, err := os.ReadDir(j.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != string(id) {
		t.Fatalf("journal holds %v, want only set %s", entries, id)
	}

	undo := rollback(t, j, id, backup.RollbackOptions{}).Rollback
	wantGone(t, masked)
	syscall.Umask(old)
	rollback(t, j, undo, backup.RollbackOptions{})
	wantMode(t, masked, 0o600)
}
