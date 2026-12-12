package backup_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/backup"
)

func skipWithoutSymlinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root is not stopped by file modes")
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	_ = os.Remove(link)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestExternalRecordsARemoval(t *testing.T) {
	j, home := newJournal(t)
	cfg := filepath.Join(home, "a.conf")
	writeFile(t, cfg, "orig\n", 0o640)

	run := j.Begin("external")
	if err := run.External([]string{cfg}, func() error { return os.Remove(cfg) }); err != nil {
		t.Fatal(err)
	}
	id := closeRun(t, run)
	if files := setByID(t, j, id).Files; len(files) != 1 || files[0].Action != backup.ActionRemoved {
		t.Fatalf("files = %+v, want one removed", files)
	}
	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, cfg, "orig\n")
	wantMode(t, cfg, 0o640)
}

func TestExternalRecordsTheSetBeforeTheProgramRuns(t *testing.T) {
	j, home := newJournal(t)
	cfg := filepath.Join(home, ".gitconfig")
	writeFile(t, cfg, "orig\n", 0o644)

	run := j.Begin("external")
	err := run.External([]string{cfg}, func() error {
		list := sets(t, j)
		if len(list) != 1 || list[0].State != backup.StateOpen || len(list[0].Files) != 1 {
			t.Fatalf("while the program runs the journal lists %+v, want one open set with the file", list)
		}
		wantBody(t, list[0].Files[0].Backup, "orig\n")
		return os.WriteFile(cfg, []byte("changed\n"), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	closeRun(t, run)
}

func TestRollbackRemovesADirectoryTheExternalProgramMade(t *testing.T) {
	j, home := newJournal(t)
	cfg := filepath.Join(home, "newdir", "git", "config")
	other := filepath.Join(home, "unmade", "config")

	run := j.Begin("external")
	err := run.External([]string{cfg, other}, func() error {
		if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
			return err
		}
		return os.WriteFile(cfg, []byte("[init]\n"), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	id := closeRun(t, run)

	rollback(t, j, id, backup.RollbackOptions{})
	wantGone(t, filepath.Join(home, "newdir"))
	wantGone(t, filepath.Join(home, "unmade"))
}

func TestExternalKeepsTheCopyWhenTheProgramReplacesTheLink(t *testing.T) {
	skipWithoutSymlinks(t)
	j, home := newJournal(t)
	target := filepath.Join(home, "dots", "gitconfig")
	writeFile(t, target, "[alias]\n", 0o644)
	link := filepath.Join(home, ".gitconfig")
	symlink(t, target, link)

	run := j.Begin("external")
	err := run.External([]string{link}, func() error {
		if err := os.Remove(link); err != nil {
			return err
		}
		return os.WriteFile(link, []byte("[init]\n"), 0o644)
	})
	if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "no longer leads to") {
		t.Fatalf("err = %v, want it to say %s no longer leads to its file", err, link)
	}
	id := closeRun(t, run)
	wantBody(t, setByID(t, j, id).Files[0].Backup, "[alias]\n")
}

func TestExternalThatPutsALinkInPlaceOfTheFileIsNotWrittenThrough(t *testing.T) {
	skipWithoutSymlinks(t)
	j, home := newJournal(t)
	cfg := filepath.Join(home, "config.toml")
	other := filepath.Join(home, "other.txt")
	writeFile(t, cfg, "orig\n", 0o644)
	writeFile(t, other, "not sdf's\n", 0o644)

	run := j.Begin("external")
	err := run.External([]string{cfg}, func() error {
		symlink(t, other, cfg)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "no longer leads to") {
		t.Fatalf("err = %v, want it to say the path no longer leads to its file", err)
	}
	id := closeRun(t, run)

	for _, force := range []bool{false, true} {
		_, err := j.Rollback(id, backup.RollbackOptions{Force: force})
		var drift *backup.DriftError
		if !errors.As(err, &drift) || !strings.Contains(drift.Files[0].Reason, "symlink") {
			t.Fatalf("force %v: err = %v, want a refusal that names the symlink", force, err)
		}
		wantBody(t, other, "not sdf's\n")
	}
	wantBody(t, setByID(t, j, id).Files[0].Backup, "orig\n")
}

func TestExternalKeepsTheCopyOfAFileItCannotReadAfterwards(t *testing.T) {
	skipAsRoot(t)
	j, home := newJournal(t)
	cfg := filepath.Join(home, "config.toml")
	writeFile(t, cfg, "orig\n", 0o644)
	t.Cleanup(func() { _ = os.Chmod(cfg, 0o644) })

	run := j.Begin("external")
	err := run.External([]string{cfg}, func() error {
		if err := os.WriteFile(cfg, []byte("changed\n"), 0o644); err != nil {
			return err
		}
		return os.Chmod(cfg, 0)
	})
	if err == nil || !strings.Contains(err.Error(), "cannot record what changed") {
		t.Fatalf("err = %v, want it to say the change could not be recorded", err)
	}
	id := closeRun(t, run)
	wantBody(t, setByID(t, j, id).Files[0].Backup, "orig\n")

	if err := os.Chmod(cfg, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Rollback(id, backup.RollbackOptions{}); err == nil {
		t.Fatal("a file whose new state was never recorded was rolled back without --force")
	}
	rollback(t, j, id, backup.RollbackOptions{Force: true})
	wantBody(t, cfg, "orig\n")
}

func TestUndoSinceNamesAFileChangedBeforeAndAfterTheMark(t *testing.T) {
	j, home := newJournal(t)
	a, b := filepath.Join(home, "a.conf"), filepath.Join(home, "b.conf")
	writeFile(t, a, "v1\n", 0o644)

	run := j.Begin("twice")
	write(t, run, a, "v2\n")
	mark := run.Mark()
	write(t, run, a, "v3\n")
	write(t, run, b, "b1\n")

	err := run.UndoSince(mark)
	if err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), "changed twice") {
		t.Fatalf("err = %v, want it to name %s", err, a)
	}
	wantGone(t, b)
	wantBody(t, a, "v3\n")
	id := closeRun(t, run)
	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, a, "v1\n")
}

func TestUndoSinceKeepsWhatItCouldNotPutBack(t *testing.T) {
	skipAsRoot(t)
	j, home := newJournal(t)
	kept := filepath.Join(home, "top", "kept.txt")
	sub := filepath.Join(home, "top", "sub")
	created := filepath.Join(sub, "created.txt")
	existing := filepath.Join(home, "locked", "existing.txt")
	writeFile(t, existing, "orig\n", 0o644)

	run := j.Begin("undo")
	write(t, run, kept, "1\n")
	mark := run.Mark()
	write(t, run, created, "2\n")
	write(t, run, existing, "sdf\n")
	for _, dir := range []string{sub, filepath.Dir(existing)} {
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	}

	if err := run.UndoSince(mark); err == nil {
		t.Fatal("UndoSince put files back inside directories it cannot write")
	}
	for _, dir := range []string{sub, filepath.Dir(existing)} {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	id := closeRun(t, run)
	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, existing, "orig\n")
	wantGone(t, filepath.Join(home, "top"))
}

func TestFailedWriteRemovesTheDirectoriesItMade(t *testing.T) {
	j, home := newJournal(t)
	path := filepath.Join(home, "new", "deep", "file.txt")
	failOn(t, path)

	run := j.Begin("fail")
	if _, err := run.Write(backup.Write{Path: path, Body: []byte("x\n")}); err == nil {
		t.Fatal("the write succeeded though its rename fails")
	}
	wantGone(t, filepath.Join(home, "new"))
}

func TestWriteOfTheSameBytesWithAnotherModeIsAChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are not kept on Windows")
	}
	j, home := newJournal(t)
	a := filepath.Join(home, "a.conf")
	writeFile(t, a, "same\n", 0o644)

	run := j.Begin("mode")
	ch, err := run.Write(backup.Write{Path: a, Body: []byte("same\n"), Mode: 0o600, Exact: true})
	if err != nil || !ch.Changed || ch.Created {
		t.Fatalf("change = %+v, %v, want an overwrite", ch, err)
	}
	id := closeRun(t, run)
	wantMode(t, a, 0o600)

	undo := rollback(t, j, id, backup.RollbackOptions{}).Rollback
	wantMode(t, a, 0o644)
	rollback(t, j, undo, backup.RollbackOptions{})
	wantMode(t, a, 0o600)
	wantBody(t, a, "same\n")
}

func TestRemoveRefusesASymlink(t *testing.T) {
	skipWithoutSymlinks(t)
	j, home := newJournal(t)
	target := filepath.Join(home, "target.txt")
	writeFile(t, target, "mine\n", 0o644)
	link := filepath.Join(home, "link.txt")
	symlink(t, target, link)

	run := j.Begin("remove")
	if err := run.Remove(link); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("the link is gone: %v", err)
	}
	wantBody(t, target, "mine\n")
}

func TestRollbackRefusesAMissingOrDamagedCopy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		wreck func(t *testing.T, copyPath string)
	}{
		{"missing", func(t *testing.T, p string) {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}},
		{"damaged", func(t *testing.T, p string) { writeFile(t, p, "tampered\n", 0o600) }},
	} {
		for _, force := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				j, home := newJournal(t)
				created, over := filepath.Join(home, "created.txt"), filepath.Join(home, "over.txt")
				writeFile(t, over, "orig\n", 0o644)
				run := j.Begin("write")
				write(t, run, created, "new\n")
				write(t, run, over, "sdf\n")
				id := closeRun(t, run)
				tc.wreck(t, setByID(t, j, id).Files[1].Backup)

				_, err := j.Rollback(id, backup.RollbackOptions{Force: force})
				if err == nil || !strings.Contains(err.Error(), "missing or damaged") {
					t.Fatalf("force %v: err = %v, want a refusal", force, err)
				}
				wantBody(t, created, "new\n")
				wantBody(t, over, "sdf\n")
				if list := sets(t, j); len(list) != 1 || list[0].State != backup.StateComplete {
					t.Fatalf("sets = %+v, want the one complete set", list)
				}
			})
		}
	}
}

func TestAFailedRollbackLeavesNoSetBehind(t *testing.T) {
	skipAsRoot(t)
	j, home := newJournal(t)
	a := filepath.Join(home, "a.conf")
	writeFile(t, a, "a1\n", 0o644)
	run := j.Begin("write")
	write(t, run, a, "a2\n")
	id := closeRun(t, run)
	setDir := filepath.Join(j.Dir(), string(id))
	if err := os.Chmod(setDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(setDir, 0o700) })

	if _, err := j.Rollback(id, backup.RollbackOptions{}); err == nil {
		t.Fatal("the rollback succeeded though it cannot mark the set")
	}
	wantBody(t, a, "a2\n")
	if list := sets(t, j); len(list) != 1 {
		t.Fatalf("sets = %+v, want only the first", list)
	}
}

func TestSetIDsThatLeaveTheJournalAreRefused(t *testing.T) {
	j, home := newJournal(t)
	a := filepath.Join(home, "a.conf")
	run := j.Begin("write")
	write(t, run, a, "a\n")
	closeRun(t, run)
	victim := filepath.Join(home, ".sdf", "victim")
	writeFile(t, filepath.Join(victim, "set.json"), `{"id":"../victim","closed":true,"files":[]}`, 0o600)

	if _, err := j.Rollback("../victim", backup.RollbackOptions{}); err == nil || !strings.Contains(err.Error(), "not a backup set id") {
		t.Fatalf("rollback err = %v, want the id refused", err)
	}
	if err := j.Prune([]backup.SetID{"../victim"}); err == nil || !strings.Contains(err.Error(), "not a backup set id") {
		t.Fatalf("prune err = %v, want the id refused", err)
	}
	if _, err := os.Stat(filepath.Join(victim, "set.json")); err != nil {
		t.Fatalf("the directory outside the journal was touched: %v", err)
	}
}

func TestPruneTakesAnIDGivenTwice(t *testing.T) {
	j, home := newJournal(t)
	run := j.Begin("write")
	write(t, run, filepath.Join(home, "a.txt"), "a\n")
	id := closeRun(t, run)

	if err := j.Prune([]backup.SetID{id, id}); err != nil {
		t.Fatal(err)
	}
	if list := sets(t, j); len(list) != 0 {
		t.Fatalf("sets = %+v, want none", list)
	}
}

func TestRollbackChainKeepsEverySetsState(t *testing.T) {
	j, home := newJournal(t)
	a := filepath.Join(home, "a.txt")
	writeFile(t, a, "v1\n", 0o644)
	run := j.Begin("write")
	write(t, run, a, "v2\n")
	first := closeRun(t, run)
	wantStates := func(step string, want map[backup.SetID]backup.State) {
		t.Helper()
		for id, state := range want {
			if got := setByID(t, j, id).State; got != state {
				t.Fatalf("after %s set %s is %s, want %s", step, id, got, state)
			}
		}
	}
	const in, out = backup.StateComplete, backup.StateRolledBack

	r1 := rollback(t, j, first, backup.RollbackOptions{}).Rollback
	wantBody(t, a, "v1\n")
	wantStates("r1", map[backup.SetID]backup.State{first: out, r1: in})

	r2 := rollback(t, j, r1, backup.RollbackOptions{}).Rollback
	wantBody(t, a, "v2\n")
	wantStates("r2", map[backup.SetID]backup.State{first: in, r1: out, r2: in})

	r3 := rollback(t, j, r2, backup.RollbackOptions{}).Rollback
	wantBody(t, a, "v1\n")
	wantStates("r3", map[backup.SetID]backup.State{first: out, r1: in, r2: out, r3: in})

	r4 := rollback(t, j, r3, backup.RollbackOptions{}).Rollback
	wantBody(t, a, "v2\n")
	wantStates("r4", map[backup.SetID]backup.State{first: in, r1: out, r2: in, r3: out, r4: in})

	rollback(t, j, first, backup.RollbackOptions{})
	wantBody(t, a, "v1\n")
}

func TestForcedRollbackOfARetargetedLinkChangesTheFileSdfWrote(t *testing.T) {
	skipWithoutSymlinks(t)
	j, home := newJournal(t)
	old, created := filepath.Join(home, "old.toml"), filepath.Join(home, "created.toml")
	elsewhere := filepath.Join(home, "elsewhere.toml")
	writeFile(t, old, "orig\n", 0o644)
	writeFile(t, elsewhere, "not sdf's\n", 0o644)
	overLink, createLink := filepath.Join(home, "over-link"), filepath.Join(home, "create-link")
	symlink(t, old, overLink)
	symlink(t, created, createLink)

	run := j.Begin("through links")
	write(t, run, overLink, "sdf\n")
	write(t, run, createLink, "sdf made this\n")
	id := closeRun(t, run)
	wantBody(t, created, "sdf made this\n")

	symlink(t, elsewhere, overLink)
	symlink(t, filepath.Join(home, "missing.toml"), createLink)
	writeFile(t, created, "edited\n", 0o600)

	if _, err := j.Rollback(id, backup.RollbackOptions{}); err == nil {
		t.Fatal("retargeted links were rolled back without --force")
	}
	undo := rollback(t, j, id, backup.RollbackOptions{Force: true}).Rollback
	wantBody(t, old, "orig\n")
	wantGone(t, created)
	wantBody(t, elsewhere, "not sdf's\n")
	kept := false
	for _, f := range setByID(t, j, undo).Files {
		if f.Target == created && f.Backup != "" {
			wantBody(t, f.Backup, "edited\n")
			kept = true
		}
	}
	if !kept {
		t.Fatal("the forced rollback did not keep the edited bytes of the file it removed")
	}
}

func TestForcedRollbackDoesNotWriteThroughALinkPutInPlaceOfTheFile(t *testing.T) {
	skipWithoutSymlinks(t)
	j, home := newJournal(t)
	cfg, made := filepath.Join(home, "config.toml"), filepath.Join(home, "made.toml")
	other := filepath.Join(home, "other.txt")
	writeFile(t, cfg, "orig\n", 0o644)
	writeFile(t, other, "not sdf's\n", 0o644)
	run := j.Begin("write")
	write(t, run, cfg, "sdf\n")
	write(t, run, made, "sdf\n")
	id := closeRun(t, run)
	symlink(t, other, cfg)
	symlink(t, other, made)

	_, err := j.Rollback(id, backup.RollbackOptions{Force: true})
	var drift *backup.DriftError
	if !errors.As(err, &drift) || len(drift.Files) != 2 || !strings.Contains(drift.Files[0].Reason, "--force does not write through") {
		t.Fatalf("err = %v, want both files refused as symlinks", err)
	}
	wantBody(t, other, "not sdf's\n")
	if s := setByID(t, j, id); s.State != backup.StateComplete {
		t.Fatalf("set is %s, want complete", s.State)
	}
}

func TestASetWhoseRollbackWasPrunedCanBeRolledBackAgain(t *testing.T) {
	j, home := newJournal(t)
	a, b := filepath.Join(home, "a.conf"), filepath.Join(home, "b.conf")
	writeFile(t, a, "a1\n", 0o644)
	writeFile(t, b, "b1\n", 0o644)
	run := j.Begin("write")
	write(t, run, a, "a2\n")
	write(t, run, b, "b2\n")
	id := closeRun(t, run)

	_, crashed, _ := crashable(crashAt{n: 2}, func() error {
		_, err := j.Rollback(id, backup.RollbackOptions{})
		return err
	})
	if !crashed {
		t.Fatal("the rollback did not die at its second rename")
	}
	wantBody(t, a, "a1\n")
	wantBody(t, b, "b2\n")
	var interrupted backup.SetID
	for _, s := range sets(t, j) {
		if s.RollbackOf != nil && *s.RollbackOf == id {
			interrupted = s.ID
		}
	}
	if _, err := j.Rollback(id, backup.RollbackOptions{}); err == nil || !strings.Contains(err.Error(), string(interrupted)) {
		t.Fatalf("err = %v, want it to point at the interrupted rollback %s", err, interrupted)
	}

	if err := j.Prune([]backup.SetID{interrupted}); err != nil {
		t.Fatal(err)
	}
	rollback(t, j, id, backup.RollbackOptions{})
	wantBody(t, a, "a1\n")
	wantBody(t, b, "b1\n")
	if s := setByID(t, j, id); s.State != backup.StateRolledBack {
		t.Fatalf("set is %s, want rolled-back", s.State)
	}
}

func TestBrokenSetJSONHidesOnlyThatSet(t *testing.T) {
	j, home := newJournal(t)
	a, b := filepath.Join(home, "a.txt"), filepath.Join(home, "b.txt")
	writeFile(t, a, "a1\n", 0o644)
	writeFile(t, b, "b1\n", 0o644)
	run := j.Begin("first")
	write(t, run, a, "a2\n")
	broken := closeRun(t, run)
	run = j.Begin("second")
	write(t, run, b, "b2\n")
	whole := closeRun(t, run)
	writeFile(t, filepath.Join(j.Dir(), string(broken), "set.json"), `{"id": "`+string(broken), 0o600)

	if _, err := j.Rollback(broken, backup.RollbackOptions{}); err == nil {
		t.Fatal("a set with a truncated set.json was rolled back")
	}
	wantBody(t, a, "a2\n")
	if list := sets(t, j); len(list) != 1 || list[0].ID != whole {
		t.Fatalf("sets = %+v, want only %s", list, whole)
	}
	rollback(t, j, whole, backup.RollbackOptions{})
	wantBody(t, b, "b1\n")
}

func TestRollbackRefusesADirectoryPutInPlaceOfAFile(t *testing.T) {
	j, home := newJournal(t)
	a, b := filepath.Join(home, "a.conf"), filepath.Join(home, "b.conf")
	writeFile(t, a, "a1\n", 0o644)
	writeFile(t, b, "b1\n", 0o644)
	run := j.Begin("write")
	write(t, run, a, "a2\n")
	write(t, run, b, "b2\n")
	id := closeRun(t, run)
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(b, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := j.Rollback(id, backup.RollbackOptions{Force: true}); err == nil {
		t.Fatal("the rollback wrote over a directory")
	}
	wantBody(t, a, "a2\n")
	if info, err := os.Lstat(b); err != nil || !info.IsDir() {
		t.Fatalf("%s is no longer a directory: %v", b, err)
	}
	if s := setByID(t, j, id); s.State != backup.StateComplete {
		t.Fatalf("set is %s, want complete", s.State)
	}
}

func TestRollbackRestoresAFileUnderAPathThatIsNotUTF8(t *testing.T) {
	j, home := newJournal(t)
	dir := filepath.Join(home, "caf\xe9")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Skipf("this filesystem refuses a name that is not UTF-8: %v", err)
	}
	cfg, made := filepath.Join(dir, "settings\xff.json"), filepath.Join(dir, "new\xfe", "hook.js")
	writeFile(t, cfg, "orig\n", 0o640)
	run := j.Begin("write")
	write(t, run, cfg, "sdf\n")
	write(t, run, made, "hook\n")
	id := closeRun(t, run)

	if _, err := j.Rollback(id, backup.RollbackOptions{}); err != nil {
		t.Fatal(err)
	}
	wantBody(t, cfg, "orig\n")
	wantMode(t, cfg, 0o640)
	wantGone(t, filepath.Dir(made))
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("the rollback left %d entries in the home, want the directory and .sdf", len(entries))
	}
}

func TestRelativeLinkUnderASymlinkedDirectoryLeadsWhereTheKernelGoes(t *testing.T) {
	skipWithoutSymlinks(t)
	j, root := newJournal(t)
	real := filepath.Join(root, "vol", "users", "cfg", "gitconfig")
	writeFile(t, real, "orig\n", 0o644)
	if err := os.MkdirAll(filepath.Join(root, "vol", "users", "me"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	symlink(t, filepath.Join(root, "vol", "users", "me"), home)
	link := filepath.Join(home, ".gitconfig")
	symlink(t, filepath.Join("..", "cfg", "gitconfig"), link)

	target, err := backup.ResolveTarget(link)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := filepath.EvalSymlinks(target); err != nil || got != want {
		t.Fatalf("ResolveTarget(%s) = %s (%v), the kernel goes to %s", link, target, err, want)
	}

	run := j.Begin("git config")
	err = run.External([]string{link}, func() error {
		return os.WriteFile(link, []byte("git\n"), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	id := closeRun(t, run)
	wantBody(t, real, "git\n")
	if _, err := j.Rollback(id, backup.RollbackOptions{}); err != nil {
		t.Fatal(err)
	}
	wantBody(t, real, "orig\n")
}

func TestRelativeLinkInAPlainDirectoryKeepsThePathAsSpelled(t *testing.T) {
	skipWithoutSymlinks(t)
	_, home := newJournal(t)
	link := filepath.Join(home, ".gitconfig")
	symlink(t, filepath.Join("dotfiles", "gitconfig"), link)

	target, err := backup.ResolveTarget(link)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "dotfiles", "gitconfig"); target != want {
		t.Fatalf("ResolveTarget(%s) = %s, want %s", link, target, want)
	}
}

// linkThroughSub makes home/sub a link to home/other/deep and home/.gitconfig
// a link to sub/../rel, spelled relative or absolute. The kernel reads that
// link as home/other/rel.
func linkThroughSub(t *testing.T, home, spelling, rel string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "other", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join("other", "deep"), filepath.Join(home, "sub"))
	text := "sub/../" + rel
	if spelling == "absolute" {
		text = home + "/" + text
	}
	link := filepath.Join(home, ".gitconfig")
	symlink(t, text, link)
	return link
}

// wantLeadsTo fails unless target, split into its directory and name as the
// journal splits it, names the file want.
func wantLeadsTo(t *testing.T, link, target, want string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(filepath.Dir(target))
	wantDir, wantErr := filepath.EvalSymlinks(filepath.Dir(want))
	if err != nil || wantErr != nil || dir != wantDir || filepath.Base(target) != filepath.Base(want) {
		t.Fatalf("ResolveTarget(%s) = %s (%v), the kernel goes to %s (%v)", link, target, err, want, wantErr)
	}
}

func TestLinkThroughASymlinkThenDotDotLeadsWhereTheKernelGoes(t *testing.T) {
	skipWithoutSymlinks(t)
	for _, spelling := range []string{"relative", "absolute"} {
		t.Run(spelling, func(t *testing.T) {
			j, home := newJournal(t)
			real := filepath.Join(home, "other", "realcfg")
			writeFile(t, real, "orig\n", 0o644)
			link := linkThroughSub(t, home, spelling, "realcfg")

			target, err := backup.ResolveTarget(link)
			if err != nil {
				t.Fatal(err)
			}
			kernel, err := filepath.EvalSymlinks(link)
			if err != nil {
				t.Fatal(err)
			}
			wantLeadsTo(t, link, target, kernel)

			run := j.Begin("git config")
			err = run.External([]string{link}, func() error {
				return os.WriteFile(link, []byte("git\n"), 0o644)
			})
			if err != nil {
				t.Fatal(err)
			}
			id := closeRun(t, run)
			wantBody(t, real, "git\n")
			if _, err := j.Rollback(id, backup.RollbackOptions{}); err != nil {
				t.Fatal(err)
			}
			wantBody(t, real, "orig\n")
		})
	}
}

func TestLinkThroughASymlinkThenDotDotToAMissingFileCreatesItWhereTheKernelWould(t *testing.T) {
	skipWithoutSymlinks(t)
	for _, spelling := range []string{"relative", "absolute"} {
		for _, rel := range []string{"realcfg", "new/realcfg"} {
			t.Run(spelling+"/"+rel, func(t *testing.T) {
				j, home := newJournal(t)
				link := linkThroughSub(t, home, spelling, rel)
				want := filepath.Join(home, "other", rel)

				run := j.Begin("write")
				write(t, run, link, "sdf\n")
				id := closeRun(t, run)
				wantBody(t, want, "sdf\n")
				if _, err := j.Rollback(id, backup.RollbackOptions{}); err != nil {
					t.Fatal(err)
				}
				wantGone(t, want)
			})
		}
	}
}

func TestASetThatNamesACopyOutsideItselfIsRefused(t *testing.T) {
	j, home := newJournal(t)
	cfg, outside := filepath.Join(home, "a.conf"), filepath.Join(home, "outside.txt")
	writeFile(t, cfg, "orig\n", 0o644)
	writeFile(t, outside, "not a backup\n", 0o644)
	run := j.Begin("write")
	write(t, run, cfg, "sdf\n")
	id := closeRun(t, run)

	manifest := filepath.Join(j.Dir(), string(id), "set.json")
	body := strings.Replace(readFile(t, manifest), `"copy": "files/0001-a.conf"`, `"copy": "files/../../../../outside.txt"`, 1)
	if !strings.Contains(body, "outside.txt") {
		t.Fatalf("set.json has no copy field to change:\n%s", body)
	}
	if err := os.WriteFile(manifest, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := j.Rollback(id, backup.RollbackOptions{Force: true})
	if err == nil || !strings.Contains(err.Error(), "outside the set") {
		t.Fatalf("Rollback = %v, want a refusal that names the copy", err)
	}
	wantBody(t, cfg, "sdf\n")
}

func TestLinkThroughAMissingDirectoryThenDotDotIsRefused(t *testing.T) {
	skipWithoutSymlinks(t)
	const original = "[ui]\ntheme = \"dark\"\n"

	t.Run("nodir/../real.toml", func(t *testing.T) {
		j, home := newJournal(t)
		grok := filepath.Join(home, ".grok")
		real := filepath.Join(grok, "real.toml")
		writeFile(t, real, original, 0o644)
		link := filepath.Join(grok, "config.toml")
		symlink(t, "nodir/../real.toml", link)

		_, err := backup.ResolveTarget(link)
		if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "nodir") {
			t.Fatalf("ResolveTarget = %v, want a refusal naming %s and nodir", err, link)
		}
		run := j.Begin("init grok --write")
		if _, err := run.Write(backup.Write{Path: link, Body: []byte("sdf\n")}); err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "nodir") {
			t.Fatalf("Write = %v, want a refusal naming %s and nodir", err, link)
		}
		if id, err := run.Close(); id != "" || err != nil {
			t.Fatalf("Close = %q, %v; want no set", id, err)
		}
		wantBody(t, real, original)
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("link = %v, %v, want it left as a symlink", info, err)
		}
	})

	t.Run("nested missing directories", func(t *testing.T) {
		_, home := newJournal(t)
		grok := filepath.Join(home, ".grok")
		real := filepath.Join(grok, "real.toml")
		writeFile(t, real, original, 0o644)
		link := filepath.Join(grok, "config.toml")
		symlink(t, "a/b/../../real.toml", link)

		_, err := backup.ResolveTarget(link)
		if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "a") {
			t.Fatalf("ResolveTarget = %v, want a refusal naming %s and the missing directory a", err, link)
		}
		wantBody(t, real, original)
	})

	t.Run("parent exists and the next directory does not", func(t *testing.T) {
		_, home := newJournal(t)
		grok := filepath.Join(home, ".grok")
		if err := os.MkdirAll(filepath.Join(grok, "a"), 0o755); err != nil {
			t.Fatal(err)
		}
		real := filepath.Join(grok, "real.toml")
		writeFile(t, real, original, 0o644)
		link := filepath.Join(grok, "config.toml")
		symlink(t, "a/b/../real.toml", link)

		_, err := backup.ResolveTarget(link)
		if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "b") {
			t.Fatalf("ResolveTarget = %v, want a refusal naming %s and the missing directory b", err, link)
		}
		wantBody(t, real, original)
	})

	t.Run("multi-hop symlink", func(t *testing.T) {
		_, home := newJournal(t)
		grok := filepath.Join(home, ".grok")
		real := filepath.Join(grok, "real.toml")
		writeFile(t, real, original, 0o644)
		hop := filepath.Join(grok, "hop")
		symlink(t, "nodir/../real.toml", hop)
		link := filepath.Join(grok, "config.toml")
		symlink(t, "hop", link)

		_, err := backup.ResolveTarget(link)
		if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "nodir") {
			t.Fatalf("ResolveTarget = %v, want a refusal naming %s and nodir", err, link)
		}
		wantBody(t, real, original)
	})

	t.Run("absolute link text", func(t *testing.T) {
		_, home := newJournal(t)
		grok := filepath.Join(home, ".grok")
		real := filepath.Join(grok, "real.toml")
		writeFile(t, real, original, 0o644)
		link := filepath.Join(grok, "config.toml")
		text := filepath.Join(grok, "nodir") + string(filepath.Separator) + ".." + string(filepath.Separator) + "real.toml"
		symlink(t, text, link)

		_, err := backup.ResolveTarget(link)
		if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "nodir") {
			t.Fatalf("ResolveTarget = %v, want a refusal naming %s and nodir", err, link)
		}
		wantBody(t, real, original)
	})

	t.Run("existing directory then dotdot still resolves", func(t *testing.T) {
		_, home := newJournal(t)
		grok := filepath.Join(home, ".grok")
		if err := os.MkdirAll(filepath.Join(grok, "keep"), 0o755); err != nil {
			t.Fatal(err)
		}
		real := filepath.Join(grok, "real.toml")
		writeFile(t, real, original, 0o644)
		link := filepath.Join(grok, "config.toml")
		symlink(t, "keep/../real.toml", link)

		target, err := backup.ResolveTarget(link)
		if err != nil {
			t.Fatal(err)
		}
		got, err := filepath.EvalSymlinks(target)
		want, wantErr := filepath.EvalSymlinks(real)
		if err != nil || wantErr != nil || got != want {
			t.Fatalf("ResolveTarget = %s (%v), kernel goes to %s (%v)", target, err, want, wantErr)
		}
	})

	t.Run("stow link into a directory that is not made yet", func(t *testing.T) {
		j, home := newJournal(t)
		grok := filepath.Join(home, ".grok")
		if err := os.MkdirAll(grok, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(grok, "config.toml")
		symlink(t, "future-dir/config.toml", link)
		want := filepath.Join(grok, "future-dir", "config.toml")

		target, err := backup.ResolveTarget(link)
		if err != nil || target != want {
			t.Fatalf("ResolveTarget = %s, %v, want %s", target, err, want)
		}
		run := j.Begin("init grok --write")
		write(t, run, link, "sdf\n")
		closeRun(t, run)
		wantBody(t, want, "sdf\n")
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("link = %v, %v, want it left as a symlink", info, err)
		}
	})

	t.Run("symlink directory then dotdot", func(t *testing.T) {
		j, home := newJournal(t)
		real := filepath.Join(home, "other", "realcfg")
		writeFile(t, real, original, 0o644)
		link := linkThroughSub(t, home, "relative", "realcfg")

		target, err := backup.ResolveTarget(link)
		if err != nil {
			t.Fatal(err)
		}
		kernel, err := filepath.EvalSymlinks(link)
		if err != nil {
			t.Fatal(err)
		}
		wantLeadsTo(t, link, target, kernel)

		run := j.Begin("init grok --write")
		write(t, run, link, "sdf\n")
		closeRun(t, run)
		wantBody(t, real, "sdf\n")
	})
}

func TestLinkThroughAFileThenDotDotNamesWhatIsInTheWay(t *testing.T) {
	skipWithoutSymlinks(t)
	cases := []struct {
		name, text, inWay, why string
		setup                  func(t *testing.T, dir string)
	}{
		{"regular file", "file/../real.toml", "file", "is not a directory", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "file"), "x\n", 0o644)
		}},
		{"link to a file", "rl/../real.toml", "rl", "is a symlink that does not lead to a directory", func(t *testing.T, dir string) {
			symlink(t, "real.toml", filepath.Join(dir, "rl"))
		}},
		{"symlink loop", "loop/../real.toml", "loop", "is a symlink that does not lead to a directory", func(t *testing.T, dir string) {
			symlink(t, "loop", filepath.Join(dir, "loop"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, home := newJournal(t)
			grok := filepath.Join(home, ".grok")
			real := filepath.Join(grok, "real.toml")
			writeFile(t, real, "[ui]\n", 0o644)
			c.setup(t, grok)
			link := filepath.Join(grok, "config.toml")
			symlink(t, c.text, link)
			if _, err := filepath.EvalSymlinks(link); err == nil {
				t.Fatalf("the kernel follows %s; the case is wrong", c.text)
			}
			_, err := backup.ResolveTarget(link)
			want := filepath.Join(grok, c.inWay) + ", which " + c.why
			if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), want) {
				t.Fatalf("ResolveTarget = %v, want a refusal naming %s and %q", err, link, want)
			}
			wantBody(t, real, "[ui]\n")
		})
	}
}

func TestRollbackRefusesToDropASharedFileTheUserEdited(t *testing.T) {
	j, home := newJournal(t)
	skill := filepath.Join(home, ".pi", "agent", "skills", "sdf-decisions", "SKILL.md")
	p2 := filepath.Join(home, "p2", ".pi", "settings.json")
	r1 := j.Begin("init pi --write")
	write(t, r1, skill, "sdf\n")
	first := closeRun(t, r1)
	r2 := j.Begin("init pi --write")
	if err := r2.Use(skill); err != nil {
		t.Fatal(err)
	}
	write(t, r2, p2, "{}\n")
	second := closeRun(t, r2)

	rollback(t, j, first, backup.RollbackOptions{})
	wantBody(t, skill, "sdf\n")
	writeFile(t, skill, "mine\n", 0o644)

	_, err := j.Rollback(second, backup.RollbackOptions{})
	var drift *backup.DriftError
	if !errors.As(err, &drift) || !strings.Contains(err.Error(), skill) {
		t.Fatalf("Rollback = %v, want a drift refusal naming %s", err, skill)
	}
	wantBody(t, skill, "mine\n")
	wantBody(t, p2, "{}\n")

	rollback(t, j, second, backup.RollbackOptions{Force: true})
	wantGone(t, skill)
	wantGone(t, p2)
}
