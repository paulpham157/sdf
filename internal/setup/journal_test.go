package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

func journalOf(t *testing.T, home string) backup.Journal {
	t.Helper()
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		t.Fatal(err)
	}
	return backup.Open(dir)
}

// journalSets lists the backup sets under home, newest first.
func journalSets(t *testing.T, home string) []backup.Set {
	t.Helper()
	sets, err := journalOf(t, home).Sets()
	if err != nil {
		t.Fatal(err)
	}
	return sets
}

// setFile finds path (the path sdf was given, or the file it resolved to)
// in the newest set that changed it.
func setFile(t *testing.T, home, path string) (backup.Set, backup.File) {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range journalSets(t, home) {
		for _, f := range s.Files {
			if f.Path == abs || f.Target == abs {
				return s, f
			}
		}
	}
	t.Fatalf("no backup set under %s changed %s", home, path)
	return backup.Set{}, backup.File{}
}

// assertBackedUp checks that the newest set that changed path kept want as
// the bytes path had before.
func assertBackedUp(t *testing.T, home, path, want string) {
	t.Helper()
	_, f := setFile(t, home, path)
	if f.Action != backup.ActionOverwrote && f.Action != backup.ActionRemoved {
		t.Fatalf("%s was %s, not overwritten", path, f.Action)
	}
	got, err := os.ReadFile(f.Backup)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("backup of %s holds %q, want %q", path, got, want)
	}
}

// assertNoSets checks that nothing under home was recorded.
func assertNoSets(t *testing.T, home string) {
	t.Helper()
	if sets := journalSets(t, home); len(sets) != 0 {
		t.Fatalf("backup sets under %s: %+v", home, sets)
	}
}

func failRenames(t *testing.T, fail func(oldpath, newpath string) error) {
	t.Helper()
	backup.RenameFile = fail
	t.Cleanup(func() { backup.RenameFile = os.Rename })
}

// legacyWrite runs sdf init --write and leaves what an sdf from before the
// backup journal left: path.sdf-bak, with the earlier bytes and mode, beside
// each file the write changed (beside the resolved file for Qwen), and
// ~/.sdf/init-created.json naming each file it created. The journal is
// removed, so Rollback falls back to those files.
func legacyWrite(t *testing.T, req Request) Result {
	t.Helper()
	plan := req
	if err := normalize(&plan); err != nil {
		t.Fatal(err)
	}
	files, err := rollbackFiles(plan)
	if err != nil {
		t.Fatal(err)
	}
	type prior struct {
		body []byte
		mode os.FileMode
	}
	resolve := func(path string) string {
		target, err := backup.ResolveTarget(path)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	before := map[string]prior{}
	for _, f := range files {
		target := resolve(f.path)
		info, err := os.Stat(target)
		if err != nil {
			continue
		}
		before[f.path] = prior{[]byte(mustReadString(t, target)), info.Mode().Perm()}
	}
	res, err := Run(req)
	if err != nil {
		t.Fatal(err, res.Text)
	}
	created := map[string]string{}
	for _, f := range files {
		target := resolve(f.path)
		body, err := os.ReadFile(target)
		if err != nil {
			continue
		}
		p, existed := before[f.path]
		switch {
		case !existed:
			created[target] = createdSum(body)
		case !bytes.Equal(body, p.body):
			base := f.path
			if f.kind == rollbackQwen {
				base = target
			}
			writeFileMode(t, base+".sdf-bak", string(p.body), p.mode)
		}
	}
	if len(created) > 0 {
		data, err := json.Marshal(createdLedger{Version: 1, Created: created})
		if err != nil {
			t.Fatal(err)
		}
		writeFileMode(t, createdLedgerPath(plan.Home), string(data), 0o600)
	}
	if err := os.RemoveAll(journalOf(t, plan.Home).Dir()); err != nil {
		t.Fatal(err)
	}
	return res
}
