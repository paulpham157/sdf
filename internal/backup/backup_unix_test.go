//go:build unix

package backup_test

import (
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
