package backup_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/backup"
)

func newJournal(t *testing.T) (backup.Journal, string) {
	t.Helper()
	home := t.TempDir()
	return backup.Open(filepath.Join(home, ".sdf", "backups")), home
}

func writeFile(t *testing.T, path, body string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func wantBody(t *testing.T, path, want string) {
	t.Helper()
	if got := readFile(t, path); got != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func wantGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s exists (err %v), want it gone", path, err)
	}
}

func wantMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %04o, want %04o", path, got, want)
	}
}

func sha(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func sets(t *testing.T, j backup.Journal) []backup.Set {
	t.Helper()
	list, err := j.Sets()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func setByID(t *testing.T, j backup.Journal, id backup.SetID) backup.Set {
	t.Helper()
	for _, s := range sets(t, j) {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("backup set %s is not listed", id)
	return backup.Set{}
}

func write(t *testing.T, run *backup.Run, path, body string) backup.Change {
	t.Helper()
	ch, err := run.Write(backup.Write{Path: path, Body: []byte(body), Mode: 0o600})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func closeRun(t *testing.T, run *backup.Run) backup.SetID {
	t.Helper()
	id, err := run.Close()
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("run kept no backup set")
	}
	return id
}

func rollback(t *testing.T, j backup.Journal, id backup.SetID, opt backup.RollbackOptions) backup.RollbackResult {
	t.Helper()
	res, err := j.Rollback(id, opt)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func paths(files []backup.File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestBackupSetShellRC(t *testing.T) {
	j, home := newJournal(t)
	rc := filepath.Join(home, ".zshrc")
	orig := "export EDITOR=vim\n"
	writeFile(t, rc, orig, 0o640)

	run := j.Begin("test write .zshrc")
	added := orig + "export PATH=\"$HOME/.sdf/bin:$PATH\"\n"
	if ch := write(t, run, rc, added); !ch.Changed || ch.Created {
		t.Fatalf("change = %+v, want an overwrite", ch)
	}
	id := closeRun(t, run)
	wantBody(t, rc, added)
	wantMode(t, rc, 0o640)

	set := setByID(t, j, id)
	if set.State != backup.StateComplete || len(set.Files) != 1 {
		t.Fatalf("set = %+v, want one complete file", set)
	}
	f := set.Files[0]
	if f.Path != rc || f.Action != backup.ActionOverwrote || f.BeforeSHA256 != sha(orig) || f.AfterSHA256 != sha(added) {
		t.Fatalf("file = %+v", f)
	}
	if !strings.HasPrefix(f.Backup, j.Dir()+string(filepath.Separator)) {
		t.Fatalf("backup %s is outside the journal %s", f.Backup, j.Dir())
	}
	wantBody(t, f.Backup, orig)
	wantMode(t, f.Backup, 0o600)

	res := rollback(t, j, id, backup.RollbackOptions{Command: "test rollback"})
	wantBody(t, rc, orig)
	wantMode(t, rc, 0o640)
	if got := paths(res.Restored); !slices.Equal(got, []string{rc}) {
		t.Fatalf("restored %v, want %s", got, rc)
	}
	if s := setByID(t, j, id); s.State != backup.StateRolledBack {
		t.Fatalf("state = %s, want rolled-back", s.State)
	}
	undo := setByID(t, j, res.Rollback)
	if undo.RollbackOf == nil || *undo.RollbackOf != id || undo.Command != "test rollback" {
		t.Fatalf("rollback set = %+v, want rollback_of %s", undo, id)
	}
}

func TestBackupSetInterrupted(t *testing.T) {
	t.Run("never closed", func(t *testing.T) {
		j, home := newJournal(t)
		a := filepath.Join(home, "a.toml")
		b := filepath.Join(home, "new", "b.json")
		writeFile(t, a, "a = 1\n", 0o600)
		run := j.Begin("interrupted")
		write(t, run, a, "a = 2\n")
		write(t, run, b, "{}\n")

		list := sets(t, j)
		if len(list) != 1 || list[0].State != backup.StateOpen || len(list[0].Files) != 2 {
			t.Fatalf("sets = %+v, want one open set with two files", list)
		}
		// The run is still in this process. A command that died would have
		// dropped the set lock with its file descriptors.
		backup.ReleaseProcessHolds()
		rollback(t, j, list[0].ID, backup.RollbackOptions{})
		wantBody(t, a, "a = 1\n")
		wantGone(t, b)
		wantGone(t, filepath.Dir(b))
	})

	for _, tc := range []struct {
		mode    string
		changed bool
	}{
		{"die-before-rename", false},
		{"die-after-rename", true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			j, home := newJournal(t)
			cfg := filepath.Join(home, ".grok", "config.toml")
			writeFile(t, cfg, "model = \"x\"\n", 0o644)
			out, err := helper(tc.mode, j.Dir(), cfg, "model = \"sdf\"\n", "").CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 3 {
				t.Fatalf("helper did not die mid-write: %v\n%s", err, out)
			}
			want := "model = \"x\"\n"
			if tc.changed {
				want = "model = \"sdf\"\n"
			}
			wantBody(t, cfg, want)

			list := sets(t, j)
			if len(list) != 1 || list[0].State != backup.StateOpen {
				t.Fatalf("sets = %+v, want one open set", list)
			}
			rollback(t, j, list[0].ID, backup.RollbackOptions{})
			wantBody(t, cfg, "model = \"x\"\n")
			wantMode(t, cfg, 0o644)
			if s := setByID(t, j, list[0].ID); s.State != backup.StateRolledBack {
				t.Fatalf("state = %s, want rolled-back", s.State)
			}
		})
	}
}

func TestBackupSetConcurrent(t *testing.T) {
	j, home := newJournal(t)
	at := time.Date(2026, 12, 12, 2, 45, 1, 0, time.UTC)
	backup.UseClock(t, at)
	const goroutines, processes = 8, 4

	old := map[string]string{}
	file := func(name string) string {
		path := filepath.Join(home, name+".conf")
		old[path] = "old " + name + "\n"
		writeFile(t, path, old[path], 0o600)
		return path
	}
	var cmds []*exec.Cmd
	for i := range processes {
		cmds = append(cmds, helper("write", j.Dir(), file(fmt.Sprintf("p%d", i)), "new\n", at.Format(time.RFC3339)))
	}
	start := make(chan struct{})
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	for i := range goroutines {
		path := file(fmt.Sprintf("g%d", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			run := j.Begin("concurrent")
			_, err := run.Write(backup.Write{Path: path, Body: []byte("new\n")})
			if err == nil {
				_, err = run.Close()
			}
			errs[i] = err
		}()
	}
	for _, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	close(start)
	wg.Wait()
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("helper process: %v", err)
		}
	}
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	list := sets(t, j)
	if len(list) != goroutines+processes {
		t.Fatalf("%d sets, want %d", len(list), goroutines+processes)
	}
	seen := map[string]bool{}
	for _, s := range list {
		if len(s.Files) != 1 || s.State != backup.StateComplete {
			t.Fatalf("set %s = %+v, want one complete file", s.ID, s)
		}
		f := s.Files[0]
		if seen[f.Path] {
			t.Fatalf("%s is in two sets", f.Path)
		}
		seen[f.Path] = true
		wantBody(t, f.Backup, old[f.Path])
	}
}

func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("BACKUP_TEST_HELPER")
	if mode == "" {
		return
	}
	if at := os.Getenv("BACKUP_TEST_CLOCK"); at != "" {
		when, err := time.Parse(time.RFC3339, at)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		backup.UseClock(t, when)
	}
	switch mode {
	case "die-before-rename":
		backup.RenameFile = func(string, string) error { os.Exit(3); return nil }
	case "die-after-rename":
		backup.RenameFile = func(from, to string) error {
			if err := os.Rename(from, to); err != nil {
				return err
			}
			os.Exit(3)
			return nil
		}
	}
	run := backup.Open(os.Getenv("BACKUP_TEST_JOURNAL")).Begin("helper " + mode)
	_, err := run.Write(backup.Write{Path: os.Getenv("BACKUP_TEST_PATH"), Body: []byte(os.Getenv("BACKUP_TEST_BODY"))})
	if err == nil {
		_, err = run.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func helper(mode, journal, path, body, clock string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"BACKUP_TEST_HELPER="+mode,
		"BACKUP_TEST_JOURNAL="+journal,
		"BACKUP_TEST_PATH="+path,
		"BACKUP_TEST_BODY="+body,
		"BACKUP_TEST_CLOCK="+clock,
	)
	return cmd
}

func TestWriteRefusesWhenTheJournalCannotBeCreated(t *testing.T) {
	home := t.TempDir()
	sdfHome := filepath.Join(home, ".sdf")
	writeFile(t, sdfHome, "a file where the SDF home should be\n", 0o600)
	j := backup.Open(filepath.Join(sdfHome, "backups"))
	cfg := filepath.Join(home, ".grok", "config.toml")
	writeFile(t, cfg, "model = \"x\"\n", 0o600)
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")

	run := j.Begin("refuse")
	if _, err := run.Write(backup.Write{Path: cfg, Body: []byte("model = \"sdf\"\n")}); err == nil || !strings.Contains(err.Error(), cfg) {
		t.Fatalf("err = %v, want a refusal that names %s", err, cfg)
	}
	if _, err := run.Write(backup.Write{Path: hook, Body: []byte("{}\n")}); err == nil {
		t.Fatal("created a file without a backup set")
	}
	wantBody(t, cfg, "model = \"x\"\n")
	wantGone(t, filepath.Dir(hook))
	if id, err := run.Close(); id != "" || err != nil {
		t.Fatalf("Close = %q, %v; want no set", id, err)
	}
}

func TestWriteOfTheSameBytesOpensNoSet(t *testing.T) {
	j, home := newJournal(t)
	cfg := filepath.Join(home, "config.toml")
	writeFile(t, cfg, "same\n", 0o644)
	run := j.Begin("noop")
	if ch := write(t, run, cfg, "same\n"); ch.Changed {
		t.Fatalf("change = %+v, want unchanged", ch)
	}
	if id, err := run.Close(); id != "" || err != nil {
		t.Fatalf("Close = %q, %v; want no set", id, err)
	}
	wantGone(t, j.Dir())
}

func TestFailedWriteIsTakenBack(t *testing.T) {
	j, home := newJournal(t)
	a := filepath.Join(home, "a.conf")
	b := filepath.Join(home, "b.conf")
	writeFile(t, a, "a1\n", 0o600)
	writeFile(t, b, "b1\n", 0o600)
	failOn(t, b)

	run := j.Begin("partly")
	write(t, run, a, "a2\n")
	if _, err := run.Write(backup.Write{Path: b, Body: []byte("b2\n")}); err == nil {
		t.Fatal("write to b succeeded")
	}
	wantBody(t, b, "b1\n")
	id := closeRun(t, run)
	if got := paths(setByID(t, j, id).Files); !slices.Equal(got, []string{a}) {
		t.Fatalf("set files %v, want only %s", got, a)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "sdf-tmp") {
			t.Fatalf("temp file %s left behind", e.Name())
		}
	}

	lone := j.Begin("fails at once")
	if _, err := lone.Write(backup.Write{Path: b, Body: []byte("b2\n")}); err == nil {
		t.Fatal("write to b succeeded")
	}
	if id, err := lone.Close(); id != "" || err != nil {
		t.Fatalf("Close = %q, %v; want no set", id, err)
	}
	if n := len(sets(t, j)); n != 1 {
		t.Fatalf("%d sets, want 1", n)
	}
}

func failOn(t *testing.T, path string) {
	t.Helper()
	t.Cleanup(func() { backup.RenameFile = os.Rename })
	backup.RenameFile = func(from, to string) error {
		if to == path {
			return errors.New("disk full")
		}
		return os.Rename(from, to)
	}
}

func TestRollbackRemovesACreatedFileAndItsDirectories(t *testing.T) {
	j, home := newJournal(t)
	grok := filepath.Join(home, ".grok")
	if err := os.Mkdir(grok, 0o755); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(grok, "skills", "sdf-decisions", "SKILL.md")
	run := j.Begin("create")
	ch, err := run.Write(backup.Write{Path: skill, Body: []byte("# skill\n"), Mode: 0o644, DirMode: 0o755})
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Created {
		t.Fatalf("change = %+v, want created", ch)
	}
	wantMode(t, skill, 0o644)
	id := closeRun(t, run)
	f := setByID(t, j, id).Files[0]
	if f.Action != backup.ActionCreated || f.Backup != "" || f.BeforeSHA256 != "" {
		t.Fatalf("file = %+v, want created with no backup", f)
	}

	res := rollback(t, j, id, backup.RollbackOptions{})
	if got := paths(res.Removed); !slices.Equal(got, []string{skill}) {
		t.Fatalf("removed %v, want %s", got, skill)
	}
	wantGone(t, filepath.Join(grok, "skills"))
	if _, err := os.Stat(grok); err != nil {
		t.Fatalf("%s was removed though it existed before: %v", grok, err)
	}
}

func TestRollbackRefusesDriftAndForceKeepsTheEdits(t *testing.T) {
	j, home := newJournal(t)
	created := filepath.Join(home, "hooks.json")
	overwritten := filepath.Join(home, "config.toml")
	writeFile(t, overwritten, "orig\n", 0o600)
	run := j.Begin("init")
	write(t, run, created, "sdf\n")
	write(t, run, overwritten, "sdf\n")
	id := closeRun(t, run)
	copyOf := setByID(t, j, id).Files[1].Backup
	writeFile(t, created, "mine created\n", 0o600)
	writeFile(t, overwritten, "mine overwritten\n", 0o600)

	_, err := j.Rollback(id, backup.RollbackOptions{})
	var drift *backup.DriftError
	if !errors.As(err, &drift) {
		t.Fatalf("err = %v, want a drift error", err)
	}
	want := []backup.Drift{
		{Path: created, Reason: "was changed after sdf wrote it"},
		{Path: overwritten, Backup: copyOf, Reason: "was changed after sdf wrote it"},
	}
	if drift.Set != id || !slices.Equal(drift.Files, want) {
		t.Fatalf("drift = %+v, want %+v", drift, want)
	}
	wantBody(t, created, "mine created\n")
	wantBody(t, overwritten, "mine overwritten\n")
	if s := setByID(t, j, id); s.State != backup.StateComplete {
		t.Fatalf("state = %s after a refused rollback", s.State)
	}

	res := rollback(t, j, id, backup.RollbackOptions{Force: true})
	wantGone(t, created)
	wantBody(t, overwritten, "orig\n")
	kept := map[string]string{}
	for _, f := range setByID(t, j, res.Rollback).Files {
		kept[f.Path] = readFile(t, f.Backup)
	}
	if kept[created] != "mine created\n" || kept[overwritten] != "mine overwritten\n" {
		t.Fatalf("rollback set kept %v, want both edited files", kept)
	}
}

func TestRollbackKeepsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	j, home := newJournal(t)
	dotfile := filepath.Join(home, "dotfiles", "zshrc")
	writeFile(t, dotfile, "a\n", 0o600)
	link := filepath.Join(home, ".zshrc")
	if err := os.Symlink(filepath.Join("dotfiles", "zshrc"), link); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(home, ".bashrc")
	missing := filepath.Join(home, "dotfiles", "bashrc")
	if err := os.Symlink(missing, dangling); err != nil {
		t.Fatal(err)
	}

	run := j.Begin("links")
	if ch := write(t, run, link, "b\n"); ch.Target != dotfile {
		t.Fatalf("wrote %s, want %s", ch.Target, dotfile)
	}
	write(t, run, dangling, "new\n")
	id := closeRun(t, run)
	wantLink := func(path, to string) {
		t.Helper()
		got, err := os.Readlink(path)
		if err != nil || got != to {
			t.Fatalf("%s -> %q (%v), want a link to %q", path, got, err, to)
		}
	}
	wantLink(link, filepath.Join("dotfiles", "zshrc"))
	wantBody(t, dotfile, "b\n")
	wantBody(t, missing, "new\n")
	if got := paths(setByID(t, j, id).Files); !slices.Equal(got, []string{link, dangling}) {
		t.Fatalf("set files %v, want the link paths", got)
	}

	rollback(t, j, id, backup.RollbackOptions{})
	wantLink(link, filepath.Join("dotfiles", "zshrc"))
	wantLink(dangling, missing)
	wantBody(t, dotfile, "a\n")
	wantGone(t, missing)
}

func TestSecondRollbackOfASetIsRefused(t *testing.T) {
	j, home := newJournal(t)
	cfg := filepath.Join(home, "config.toml")
	writeFile(t, cfg, "1\n", 0o600)
	run := j.Begin("write")
	write(t, run, cfg, "2\n")
	id := closeRun(t, run)
	rollback(t, j, id, backup.RollbackOptions{})
	writeFile(t, cfg, "3\n", 0o600)

	if _, err := j.Rollback(id, backup.RollbackOptions{Force: true}); err == nil {
		t.Fatal("second rollback succeeded")
	}
	wantBody(t, cfg, "3\n")
	if n := len(sets(t, j)); n != 2 {
		t.Fatalf("%d sets, want the set and its one rollback", n)
	}
}

func TestRollingBackARollbackRestoresTheSet(t *testing.T) {
	j, home := newJournal(t)
	cfg := filepath.Join(home, "config.toml")
	writeFile(t, cfg, "1\n", 0o600)
	run := j.Begin("write")
	write(t, run, cfg, "2\n")
	first := closeRun(t, run)
	undo := rollback(t, j, first, backup.RollbackOptions{}).Rollback
	wantBody(t, cfg, "1\n")

	redo := rollback(t, j, undo, backup.RollbackOptions{}).Rollback
	wantBody(t, cfg, "2\n")
	if s := setByID(t, j, first); s.State != backup.StateComplete {
		t.Fatalf("first set is %s, want complete again", s.State)
	}
	if s := setByID(t, j, undo); s.State != backup.StateRolledBack {
		t.Fatalf("rollback set is %s, want rolled-back", s.State)
	}
	if s := setByID(t, j, redo); s.RollbackOf == nil || *s.RollbackOf != undo {
		t.Fatalf("redo set = %+v, want rollback_of %s", s, undo)
	}

	rollback(t, j, first, backup.RollbackOptions{})
	wantBody(t, cfg, "1\n")
}

func TestRollingBackARollbackMakesTheDirectoriesAgainWithTheirModes(t *testing.T) {
	j, home := newJournal(t)
	p, q := filepath.Join(home, "p"), filepath.Join(home, "p", "q")
	prices := filepath.Join(q, "prices.json")
	run := j.Begin("create")
	if _, err := run.Write(backup.Write{Path: prices, Body: []byte("{}\n"), Mode: 0o644, DirMode: 0o755}); err != nil {
		t.Fatal(err)
	}
	first := closeRun(t, run)
	if err := os.Chmod(q, 0o750); err != nil {
		t.Fatal(err)
	}

	undo := rollback(t, j, first, backup.RollbackOptions{}).Rollback
	wantGone(t, p)

	redo := rollback(t, j, undo, backup.RollbackOptions{}).Rollback
	wantBody(t, prices, "{}\n")
	wantMode(t, p, 0o755)
	wantMode(t, q, 0o750)

	rollback(t, j, redo, backup.RollbackOptions{})
	wantGone(t, p)
}

func TestRemoveDirIsMadeAgainByARollback(t *testing.T) {
	j, home := newJournal(t)
	chain := filepath.Join(home, "hooks", "sdf-chain.d")
	hook := filepath.Join(chain, "pre-push")
	writeFile(t, hook, "#!/bin/sh\n", 0o755)
	kept := filepath.Join(home, "hooks", "kept")
	writeFile(t, filepath.Join(kept, "user-file"), "mine\n", 0o644)

	run := j.Begin("uninstall")
	if err := run.Remove(hook); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{chain, kept, filepath.Join(home, "missing"), hook} {
		if err := run.RemoveDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	id := closeRun(t, run)
	wantGone(t, chain)
	wantBody(t, filepath.Join(kept, "user-file"), "mine\n")

	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, hook, "#!/bin/sh\n")
	wantMode(t, hook, 0o755)
	wantMode(t, chain, 0o755)
}

func TestRollbackIsAllOrNothing(t *testing.T) {
	j, home := newJournal(t)
	a := filepath.Join(home, "a.conf")
	b := filepath.Join(home, "b.conf")
	writeFile(t, a, "a1\n", 0o640)
	writeFile(t, b, "b1\n", 0o600)
	run := j.Begin("write")
	write(t, run, a, "a2\n")
	write(t, run, b, "b2\n")
	id := closeRun(t, run)

	failOn(t, b)
	if _, err := j.Rollback(id, backup.RollbackOptions{}); err == nil {
		t.Fatal("rollback succeeded though b could not be written")
	}
	wantBody(t, a, "a2\n")
	wantMode(t, a, 0o640)
	wantBody(t, b, "b2\n")
	list := sets(t, j)
	if len(list) != 1 || list[0].State != backup.StateComplete {
		t.Fatalf("sets = %+v, want only the original, still complete", list)
	}

	backup.RenameFile = os.Rename
	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, a, "a1\n")
	wantBody(t, b, "b1\n")
}

func TestPrune(t *testing.T) {
	j, home := newJournal(t)
	a := filepath.Join(home, "a.conf")
	b := filepath.Join(home, "b.conf")
	runA := j.Begin("a")
	write(t, runA, a, "a\n")
	first := closeRun(t, runA)
	runB := j.Begin("b")
	write(t, runB, b, "b\n")
	second := closeRun(t, runB)

	if err := j.Prune([]backup.SetID{first, "20000101-000000-01"}); err == nil {
		t.Fatal("prune of an unknown id succeeded")
	}
	if n := len(sets(t, j)); n != 2 {
		t.Fatalf("%d sets after a refused prune, want 2", n)
	}
	if err := j.Prune([]backup.SetID{first}); err != nil {
		t.Fatal(err)
	}
	list := sets(t, j)
	if len(list) != 1 || list[0].ID != second {
		t.Fatalf("sets = %+v, want only %s", list, second)
	}
	wantBody(t, a, "a\n")
	if _, err := j.Rollback(first, backup.RollbackOptions{}); err == nil {
		t.Fatal("rolled back a pruned set")
	}
}

func TestPruneBefore(t *testing.T) {
	j, home := newJournal(t)
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	backup.UseClock(t, at)
	old := j.Begin("old")
	write(t, old, filepath.Join(home, "a.conf"), "a\n")
	oldID := closeRun(t, old)
	backup.UseClock(t, at.Add(time.Hour))
	recent := j.Begin("recent")
	write(t, recent, filepath.Join(home, "b.conf"), "b\n")
	recentID := closeRun(t, recent)

	pruned, err := j.PruneBefore(at.Add(30 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pruned, []backup.SetID{oldID}) {
		t.Fatalf("pruned %v, want %s", pruned, oldID)
	}
	list := sets(t, j)
	if len(list) != 1 || list[0].ID != recentID {
		t.Fatalf("sets = %+v, want only %s", list, recentID)
	}
	wantBody(t, filepath.Join(home, "a.conf"), "a\n")
}

func TestUndoSince(t *testing.T) {
	j, home := newJournal(t)
	a := filepath.Join(home, "a.conf")
	writeFile(t, a, "a1\n", 0o600)
	b := filepath.Join(home, "agent", "b.json")

	run := j.Begin("init")
	write(t, run, a, "a2\n")
	mark := run.Mark()
	write(t, run, b, "{}\n")
	if err := run.UndoSince(mark); err != nil {
		t.Fatal(err)
	}
	wantBody(t, a, "a2\n")
	wantGone(t, filepath.Dir(b))
	id := closeRun(t, run)
	if got := paths(setByID(t, j, id).Files); !slices.Equal(got, []string{a}) {
		t.Fatalf("set files %v, want only %s", got, a)
	}

	all := j.Begin("init again")
	write(t, all, a, "a3\n")
	write(t, all, b, "{}\n")
	if err := all.UndoSince(backup.Mark{}); err != nil {
		t.Fatal(err)
	}
	wantBody(t, a, "a2\n")
	wantGone(t, filepath.Dir(b))
	if id, err := all.Close(); id != "" || err != nil {
		t.Fatalf("Close = %q, %v; want no set after undoing everything", id, err)
	}
	if n := len(sets(t, j)); n != 1 {
		t.Fatalf("%d sets, want 1", n)
	}
}

func TestExternalRecordsOnlyTheFileItChanged(t *testing.T) {
	j, home := newJournal(t)
	gitconfig := filepath.Join(home, ".gitconfig")
	xdg := filepath.Join(home, ".config", "git", "config")
	orig := "[alias]\n\tco = checkout\n"
	writeFile(t, gitconfig, orig, 0o644)
	candidates := []string{gitconfig, xdg}

	run := j.Begin("git config --global init.templateDir")
	err := run.External(candidates, func() error {
		return os.WriteFile(gitconfig, []byte(orig+"[init]\n\ttemplateDir = /t\n"), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	id := closeRun(t, run)
	files := setByID(t, j, id).Files
	if len(files) != 1 || files[0].Path != gitconfig || files[0].Action != backup.ActionOverwrote {
		t.Fatalf("files = %+v, want only %s overwritten", files, gitconfig)
	}
	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, gitconfig, orig)

	failing := j.Begin("git config fails halfway")
	boom := errors.New("git failed")
	err = failing.External(candidates, func() error {
		writeFile(t, xdg, "[user]\n", 0o644)
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	created := closeRun(t, failing)
	if files := setByID(t, j, created).Files; len(files) != 1 || files[0].Path != xdg || files[0].Action != backup.ActionCreated {
		t.Fatalf("files = %+v, want only %s created", files, xdg)
	}

	before := len(sets(t, j))
	idle := j.Begin("git config no-op")
	if err := idle.External(candidates, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if n := len(sets(t, j)); n != before {
		t.Fatalf("%d sets after a no-op command, want %d even before Close", n, before)
	}
	if id, err := idle.Close(); id != "" || err != nil {
		t.Fatalf("Close = %q, %v; want no set", id, err)
	}
}

func TestRemove(t *testing.T) {
	j, home := newJournal(t)
	hook := filepath.Join(home, "repo", ".git", "hooks", "post-commit")
	writeFile(t, hook, "#!/bin/sh\n", 0o755)
	run := j.Begin("uninstall")
	if err := run.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if err := run.Remove(filepath.Join(home, "missing")); err != nil {
		t.Fatalf("removing a missing file: %v", err)
	}
	wantGone(t, hook)
	id := closeRun(t, run)
	if f := setByID(t, j, id).Files[0]; f.Action != backup.ActionRemoved || f.AfterSHA256 != "" {
		t.Fatalf("file = %+v, want removed", f)
	}
	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, hook, "#!/bin/sh\n")
	wantMode(t, hook, 0o755)
}

func TestSetJSONView(t *testing.T) {
	j, home := newJournal(t)
	cfg := filepath.Join(home, "config.toml")
	writeFile(t, cfg, "orig\n", 0o600)
	run := j.Begin("init grok --write")
	write(t, run, cfg, "sdf\n")
	id := closeRun(t, run)
	undo := rollback(t, j, id, backup.RollbackOptions{Command: "rollback " + string(id)}).Rollback

	body, err := json.Marshal(map[string]any{"sets": sets(t, j)})
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		Sets []map[string]any `json:"sets"`
	}
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, s := range view.Sets {
		byID[s["id"].(string)] = s
	}
	set, rb := byID[string(id)], byID[string(undo)]
	if set == nil || rb == nil {
		t.Fatalf("view %s lacks %s or %s", body, id, undo)
	}
	if v, ok := set["rollback_of"]; !ok || v != nil {
		t.Fatalf("rollback_of = %v (present %v), want null", v, ok)
	}
	if rb["rollback_of"] != string(id) || set["state"] != "rolled-back" || set["command"] != "init grok --write" {
		t.Fatalf("view = %s", body)
	}
	if _, err := time.Parse(time.RFC3339, set["time"].(string)); err != nil {
		t.Fatalf("time: %v", err)
	}
	if set["bytes"] != float64(len("orig\n")) {
		t.Fatalf("bytes = %v, want %d", set["bytes"], len("orig\n"))
	}
	files := set["files"].([]any)
	f := files[0].(map[string]any)
	want := map[string]any{
		"path": cfg, "action": "overwrote", "backup": f["backup"],
		"before_sha256": sha("orig\n"), "after_sha256": sha("sdf\n"),
	}
	if len(f) != len(want) || f["backup"] == "" {
		t.Fatalf("file view = %v, want exactly the keys of %v", f, want)
	}
	for k, v := range want {
		if f[k] != v {
			t.Fatalf("file view %s = %v, want %v", k, f[k], v)
		}
	}
	if strings.Contains(string(body), "orig\\n") || strings.Contains(string(body), "sdf\\n") {
		t.Fatalf("view holds file contents: %s", body)
	}

	empty, err := json.Marshal(map[string]any{"sets": sets(t, backup.Open(t.TempDir()))})
	if err != nil {
		t.Fatal(err)
	}
	if string(empty) != `{"sets":[]}` {
		t.Fatalf("empty journal view = %s", empty)
	}
}

func TestParseSetID(t *testing.T) {
	for _, ok := range []string{"20261212-024501-01", "20261212-024501-100"} {
		if _, err := backup.ParseSetID(ok); err != nil {
			t.Errorf("ParseSetID(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../x", "20261212-024501-1", "20261212-024501-01/../x", "20261312-024501-01", "x20261212-024501-01"} {
		if _, err := backup.ParseSetID(bad); err == nil {
			t.Errorf("ParseSetID(%q) accepted it", bad)
		}
	}
}
