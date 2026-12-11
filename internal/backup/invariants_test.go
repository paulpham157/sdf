package backup_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/backup"
)

// The checks in this file run the real package over every scenario in a
// small, stated scope and compare the disk with promises a user relies on.
// .grok/skills/verify-backup-journal/SKILL.md says what the scope is, what
// each promise protects, and how to read a failure.

type fileSnap struct {
	Exists bool
	Body   string
	Mode   fs.FileMode
}

func snapOf(path string) (fileSnap, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileSnap{}, nil
	}
	if err != nil {
		return fileSnap{}, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return fileSnap{}, err
	}
	s := fileSnap{Exists: true, Body: string(body)}
	if runtime.GOOS != "windows" {
		s.Mode = info.Mode().Perm()
	}
	return s, nil
}

type world struct {
	home string
	j    backup.Journal
	a, b string
}

func (w world) tracked() []string { return []string{w.a, w.b} }

func (w world) snap() (map[string]fileSnap, error) {
	out := map[string]fileSnap{}
	for _, p := range w.tracked() {
		s, err := snapOf(p)
		if err != nil {
			return nil, err
		}
		out[p] = s
	}
	return out, nil
}

// newWorld is a home with one existing file (a, mode 0644) and one file that
// does not exist yet under a directory that does not exist yet (b).
func newWorld(root string) (world, error) {
	home, err := os.MkdirTemp(root, "home-")
	if err != nil {
		return world{}, err
	}
	w := world{
		home: home,
		j:    backup.Open(filepath.Join(home, ".sdf", "backups")),
		a:    filepath.Join(home, "a.toml"),
		b:    filepath.Join(home, "new", "b.json"),
	}
	if err := os.WriteFile(w.a, []byte("a = original\n"), 0o644); err != nil {
		return world{}, err
	}
	return w, os.Chmod(w.a, 0o644)
}

type sdfOp struct {
	name string
	do   func(w world, r *backup.Run) error
}

var sdfOps = []sdfOp{
	{"sdf overwrites a", func(w world, r *backup.Run) error {
		_, err := r.Write(backup.Write{Path: w.a, Body: []byte("a = sdf\n"), Mode: 0o600})
		return err
	}},
	{"sdf writes a again", func(w world, r *backup.Run) error {
		_, err := r.Write(backup.Write{Path: w.a, Body: []byte("a = sdf, second write\n"), Mode: 0o600})
		return err
	}},
	{"sdf creates b", func(w world, r *backup.Run) error {
		_, err := r.Write(backup.Write{Path: w.b, Body: []byte("{\"b\":\"sdf\"}\n"), Mode: 0o600})
		return err
	}},
	{"sdf removes a", func(w world, r *backup.Run) error {
		return r.Remove(w.a)
	}},
}

type userAction struct {
	name string
	// do reports the file the user changed ("" for none) and whether the
	// action applies to this world.
	do func(w world) (string, bool, error)
}

func userEdit(pick func(world) string) func(world) (string, bool, error) {
	return func(w world) (string, bool, error) {
		path := pick(w)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		if _, err := f.WriteString("# mine\n"); err != nil {
			_ = f.Close()
			return "", false, err
		}
		return path, true, f.Close()
	}
}

func userDelete(pick func(world) string) func(world) (string, bool, error) {
	return func(w world) (string, bool, error) {
		path := pick(w)
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return path, err == nil, err
	}
}

var userActions = []userAction{
	{"the user changes nothing", func(world) (string, bool, error) { return "", true, nil }},
	{"the user edits a", userEdit(func(w world) string { return w.a })},
	{"the user edits b", userEdit(func(w world) string { return w.b })},
	{"the user deletes a", userDelete(func(w world) string { return w.a })},
	{"the user deletes b", userDelete(func(w world) string { return w.b })},
}

// crashAt stops the process model at the n-th replacement of a user file,
// just before or just after the rename. n == 0 never crashes.
type crashAt struct {
	n     int
	after bool
}

func (c crashAt) String() string {
	if c.n == 0 {
		return ""
	}
	when := "before"
	if c.after {
		when = "after"
	}
	return fmt.Sprintf(" [sdf dies %s file replacement %d]", when, c.n)
}

type died struct{}

// crashable runs fn with backup.RenameFile counting replacements and
// panicking at c. A panic unwinds past every cleanup in the package, which
// is what a killed process does: whatever is on disk stays as it is.
func crashable(c crashAt, fn func() error) (calls int, crashed bool, err error) {
	prev := backup.RenameFile
	defer func() { backup.RenameFile = prev }()
	backup.RenameFile = func(oldpath, newpath string) error {
		calls++
		if calls != c.n {
			return os.Rename(oldpath, newpath)
		}
		if c.after {
			if err := os.Rename(oldpath, newpath); err != nil {
				return err
			}
		}
		panic(died{})
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(died); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	return calls, false, fn()
}

type scenario struct {
	ops   []int
	c1    crashAt
	user  int
	force bool
	c3    crashAt
}

func (sc scenario) String() string {
	var steps []string
	for _, i := range sc.ops {
		steps = append(steps, sdfOps[i].name)
	}
	rb := "sdf rollback"
	if sc.force {
		rb += " --force"
	}
	return strings.Join(steps, "; ") + sc.c1.String() + "; " + userActions[sc.user].name + "; " + rb + sc.c3.String()
}

type outcome struct {
	renames1, renames3 int
	applies            bool
}

func holdsCopy(sets []backup.Set, body string) bool {
	for _, s := range sets {
		for _, f := range s.Files {
			if f.Backup == "" {
				continue
			}
			if got, err := os.ReadFile(f.Backup); err == nil && string(got) == body {
				return true
			}
		}
	}
	return false
}

func backedUp(sets []backup.Set, path string, orig fileSnap) bool {
	for _, s := range sets {
		for _, f := range s.Files {
			if f.Path != path {
				continue
			}
			if !orig.Exists {
				if f.Action == backup.ActionCreated {
					return true
				}
				continue
			}
			if got, err := os.ReadFile(f.Backup); err == nil && string(got) == orig.Body {
				return true
			}
		}
	}
	return false
}

func setState(j backup.Journal, id backup.SetID) (backup.State, error) {
	sets, err := j.Sets()
	if err != nil {
		return "", err
	}
	for _, s := range sets {
		if s.ID == id {
			return s.State, nil
		}
	}
	return "", fmt.Errorf("set %s is no longer listed", id)
}

// play runs one scenario on a fresh home and returns the first broken
// promise as an error.
func play(root string, sc scenario) (out outcome, err error) {
	w, err := newWorld(root)
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(w.home)
	orig, err := w.snap()
	if err != nil {
		return out, err
	}

	run := w.j.Begin("sdf init")
	// inflight is what the files looked like when the change that was under
	// way began. If sdf dies during that change, a file left in that state
	// is still sdf's doing.
	inflight := orig
	var crashed bool
	out.renames1, crashed, err = crashable(sc.c1, func() error {
		for _, i := range sc.ops {
			if inflight, err = w.snap(); err != nil {
				return err
			}
			if err := sdfOps[i].do(w, run); err != nil {
				return fmt.Errorf("%s: %w", sdfOps[i].name, err)
			}
		}
		_, err := run.Close()
		return err
	})
	if err != nil {
		return out, fmt.Errorf("the sdf command failed: %w", err)
	}
	if sc.c1.n > 0 && !crashed {
		return out, nil
	}
	wantState := backup.StateComplete
	if crashed {
		wantState = backup.StateOpen
	}

	sets, err := w.j.Sets()
	if err != nil {
		return out, err
	}
	after1, err := w.snap()
	if err != nil {
		return out, err
	}
	for _, p := range w.tracked() {
		if after1[p] != orig[p] && !backedUp(sets, p, orig[p]) {
			return out, fmt.Errorf("BACKUP-FIRST: %s was changed and no backup set holds it as it was", filepath.Base(p))
		}
	}
	if len(sets) != 1 {
		return out, fmt.Errorf("want one backup set after one command, got %d", len(sets))
	}
	set := sets[0]
	if set.State != wantState {
		return out, fmt.Errorf("the set is %s, want %s", set.State, wantState)
	}
	listed := map[string]bool{}
	for _, f := range set.Files {
		listed[f.Path] = true
	}

	changed, applies, err := userActions[sc.user].do(w)
	if err != nil {
		return out, err
	}
	if !applies {
		return out, nil
	}
	pre, err := w.snap()
	if err != nil {
		return out, err
	}
	drift := changed != "" && listed[changed] && pre[changed] != orig[changed]
	if crashed && drift && pre[changed].Exists == inflight[changed].Exists && pre[changed].Body == inflight[changed].Body {
		drift = false
	}
	mine := ""
	if changed != "" && pre[changed].Exists {
		mine = pre[changed].Body
	}

	opt := backup.RollbackOptions{Force: sc.force, Command: "sdf rollback"}
	var rbErr error
	out.renames3, crashed, _ = crashable(sc.c3, func() error {
		_, rbErr = w.j.Rollback(set.ID, opt)
		return nil
	})
	if sc.c3.n > 0 && !crashed {
		return out, nil
	}
	out.applies = true

	if drift && !sc.force {
		var de *backup.DriftError
		if !errors.As(rbErr, &de) {
			return out, fmt.Errorf("REFUSE-ON-DRIFT: rollback returned %v, want a drift refusal", rbErr)
		}
		now, err := w.snap()
		if err != nil {
			return out, err
		}
		for _, p := range w.tracked() {
			if now[p] != pre[p] {
				return out, fmt.Errorf("REFUSE-ON-DRIFT: a refused rollback changed %s", filepath.Base(p))
			}
		}
		named := false
		for _, d := range de.Files {
			if d.Path != changed {
				continue
			}
			named = true
			if orig[changed].Exists {
				if got, err := os.ReadFile(d.Backup); err != nil || string(got) != orig[changed].Body {
					return out, fmt.Errorf("REFUSE-ON-DRIFT: the refusal names a backup of %s that is not the original", filepath.Base(changed))
				}
			}
		}
		if !named {
			return out, fmt.Errorf("REFUSE-ON-DRIFT: the refusal does not name %s", filepath.Base(changed))
		}
		after, err := w.j.Sets()
		if err != nil {
			return out, err
		}
		if len(after) != 1 || after[0].State != wantState {
			return out, fmt.Errorf("REFUSE-ON-DRIFT: a refused rollback changed the journal")
		}
		return out, nil
	}

	if crashed {
		sets, err := w.j.Sets()
		if err != nil {
			return out, err
		}
		now, err := w.snap()
		if err != nil {
			return out, err
		}
		for _, p := range w.tracked() {
			if listed[p] && orig[p].Exists && now[p].Body != orig[p].Body && !holdsCopy(sets, orig[p].Body) {
				return out, fmt.Errorf("NOTHING-LOST: after the rollback died, the original %s is nowhere", filepath.Base(p))
			}
		}
		if mine != "" && now[changed].Body != mine && !holdsCopy(sets, mine) {
			return out, fmt.Errorf("NOTHING-LOST: after the rollback died, the user's %s is nowhere", filepath.Base(changed))
		}
		var open *backup.Set
		for i, s := range sets {
			if s.RollbackOf != nil && *s.RollbackOf == set.ID && s.State == backup.StateOpen {
				open = &sets[i]
			}
		}
		if open == nil {
			return out, fmt.Errorf("STAYS-REVERSIBLE: the rollback died and left no open rollback set")
		}
		if _, err := w.j.Rollback(set.ID, opt); err == nil || !strings.Contains(err.Error(), string(open.ID)) {
			return out, fmt.Errorf("STAYS-REVERSIBLE: a second rollback of the set returned %v, want a refusal that names %s", err, open.ID)
		}
		if _, err := w.j.Rollback(open.ID, backup.RollbackOptions{}); err != nil {
			return out, fmt.Errorf("STAYS-REVERSIBLE: the interrupted rollback cannot be undone: %w", err)
		}
		undone, err := w.snap()
		if err != nil {
			return out, err
		}
		for _, p := range w.tracked() {
			if undone[p] != pre[p] {
				return out, fmt.Errorf("STAYS-REVERSIBLE: undoing the interrupted rollback left %s as %+v, want %+v", filepath.Base(p), undone[p], pre[p])
			}
		}
		if st, err := setState(w.j, set.ID); err != nil || st != wantState {
			return out, fmt.Errorf("STAYS-REVERSIBLE: after undoing the interrupted rollback the set is %s (%v), want %s", st, err, wantState)
		}
		if _, err := w.j.Rollback(set.ID, opt); err != nil {
			return out, fmt.Errorf("STAYS-REVERSIBLE: the set cannot be rolled back after the recovery: %w", err)
		}
	} else if rbErr != nil {
		if wantState == backup.StateOpen {
			return out, fmt.Errorf("STAYS-REVERSIBLE: the interrupted command cannot be rolled back: %w", rbErr)
		}
		return out, fmt.Errorf("ALL-OR-NOTHING: rollback failed: %w", rbErr)
	}

	final, err := w.snap()
	if err != nil {
		return out, err
	}
	for _, p := range w.tracked() {
		want := pre[p]
		if listed[p] {
			want = orig[p]
		}
		if final[p] != want {
			return out, fmt.Errorf("ALL-OR-NOTHING: after rollback %s is %+v, want %+v", filepath.Base(p), final[p], want)
		}
	}
	if st, err := setState(w.j, set.ID); err != nil || st != backup.StateRolledBack {
		return out, fmt.Errorf("ALL-OR-NOTHING: after rollback the set is %s (%v), want rolled-back", st, err)
	}
	if mine != "" && listed[changed] && final[changed].Body != mine {
		sets, err := w.j.Sets()
		if err != nil {
			return out, err
		}
		if !holdsCopy(sets, mine) {
			return out, fmt.Errorf("NOTHING-LOST: rollback --force dropped the user's %s", filepath.Base(changed))
		}
	}
	if sc.c1.n == 0 && sc.c3.n == 0 && listed[w.b] {
		if _, err := os.Lstat(filepath.Dir(w.b)); !errors.Is(err, fs.ErrNotExist) {
			return out, fmt.Errorf("ALL-OR-NOTHING: rollback left the directory sdf created for b")
		}
	}
	return out, nil
}

func opSequences(maxLen int) [][]int {
	var out [][]int
	var grow func(seq []int)
	grow = func(seq []int) {
		if len(seq) > 0 {
			out = append(out, append([]int(nil), seq...))
		}
		if len(seq) == maxLen {
			return
		}
	next:
		for i := range sdfOps {
			for _, used := range seq {
				if used == i {
					continue next
				}
			}
			grow(append(seq, i))
		}
	}
	grow(nil)
	return out
}

func crashes(renames int) []crashAt {
	out := []crashAt{{}}
	for n := 1; n <= renames; n++ {
		out = append(out, crashAt{n, false}, crashAt{n, true})
	}
	return out
}

// TestJournalInvariants plays every scenario in scope: each ordered choice
// of up to journalDepth distinct sdf changes in one command, the command
// dying before or after any file replacement, one user action, a rollback
// with and without --force, and that rollback dying before or after any
// file replacement, followed by the documented recovery.
func TestJournalInvariants(t *testing.T) {
	depth := 2
	if d, err := strconv.Atoi(os.Getenv("SDF_VERIFY_JOURNAL_DEPTH")); err == nil && d >= 1 && d <= len(sdfOps) {
		depth = d
	}
	backup.SkipSync(t)
	root := t.TempDir()
	played := 0
	for _, ops := range opSequences(depth) {
		base, err := play(root, scenario{ops: ops})
		if err != nil {
			t.Fatalf("%s\n  %v", scenario{ops: ops}, err)
		}
		for _, c1 := range crashes(base.renames1) {
			for user := range userActions {
				for _, force := range []bool{false, true} {
					if force && user == 0 {
						continue
					}
					sc := scenario{ops: ops, c1: c1, user: user, force: force}
					probe, err := play(root, sc)
					if err != nil {
						t.Fatalf("%s\n  %v", sc, err)
					}
					if !probe.applies {
						continue
					}
					played++
					for _, c3 := range crashes(probe.renames3)[1:] {
						sc.c3 = c3
						res, err := play(root, sc)
						if err != nil {
							t.Fatalf("%s\n  %v", sc, err)
						}
						if res.applies {
							played++
						}
					}
				}
			}
		}
	}
	if played == 0 {
		t.Fatal("no scenario was played")
	}
	t.Logf("%d scenarios, depth %d", played, depth)
}

// TestJournalInvariantsTwoCommands interleaves the writes of two sdf
// commands that start in the same second, in every order, and closes them in
// both orders. Each command must keep its own set with its own copies, and
// rolling both back in either order must restore every file. A directory
// both wrote into goes when the command that created it is rolled back last;
// in the other order it stays, empty.
func TestJournalInvariantsTwoCommands(t *testing.T) {
	backup.UseClock(t, time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC))
	backup.SkipSync(t)
	root := t.TempDir()
	type write struct {
		run  int
		file string
		body string
	}
	first := []write{{0, "a.toml", "a = first\n"}, {0, "new/b.json", "{\"b\":\"first\"}\n"}}
	second := []write{{1, "c.toml", "c = second\n"}, {1, "new/d.json", "{\"d\":\"second\"}\n"}}
	var orders [][]write
	var merge func(done, x, y []write)
	merge = func(done, x, y []write) {
		if len(x) == 0 && len(y) == 0 {
			orders = append(orders, append([]write(nil), done...))
			return
		}
		if len(x) > 0 {
			merge(append(done, x[0]), x[1:], y)
		}
		if len(y) > 0 {
			merge(append(done[:len(done):len(done)], y[0]), x, y[1:])
		}
	}
	merge(nil, first, second)

	for i, order := range orders {
		for _, closeFirst := range []int{0, 1} {
			for _, rollbackFirst := range []int{0, 1} {
				name := fmt.Sprintf("order %d, command %d closes first, command %d is rolled back first", i, closeFirst+1, rollbackFirst+1)
				home, err := os.MkdirTemp(root, "home-")
				if err != nil {
					t.Fatal(err)
				}
				j := backup.Open(filepath.Join(home, ".sdf", "backups"))
				orig := map[string]fileSnap{}
				for _, seed := range []string{"a.toml", "c.toml"} {
					p := filepath.Join(home, seed)
					if err := os.WriteFile(p, []byte(seed+" original\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				files := []string{"a.toml", "new/b.json", "c.toml", "new/d.json"}
				for _, f := range files {
					s, err := snapOf(filepath.Join(home, f))
					if err != nil {
						t.Fatal(err)
					}
					orig[f] = s
				}
				runs := []*backup.Run{j.Begin("sdf init one"), j.Begin("sdf init two")}
				for _, w := range order {
					if _, err := runs[w.run].Write(backup.Write{Path: filepath.Join(home, w.file), Body: []byte(w.body)}); err != nil {
						t.Fatalf("%s: TWO-COMMANDS: command %d could not write %s: %v", name, w.run+1, w.file, err)
					}
				}
				ids := make([]backup.SetID, 2)
				for _, r := range []int{closeFirst, 1 - closeFirst} {
					if ids[r], err = runs[r].Close(); err != nil {
						t.Fatalf("%s: TWO-COMMANDS: command %d could not close its set: %v", name, r+1, err)
					}
				}
				if ids[0] == "" || ids[1] == "" || ids[0] == ids[1] {
					t.Fatalf("%s: TWO-COMMANDS: set ids %q and %q, want two different sets", name, ids[0], ids[1])
				}
				list, err := j.Sets()
				if err != nil {
					t.Fatal(err)
				}
				if len(list) != 2 {
					t.Fatalf("%s: TWO-COMMANDS: %d sets listed, want 2", name, len(list))
				}
				for _, s := range list {
					want := first
					if s.ID == ids[1] {
						want = second
					}
					if len(s.Files) != len(want) {
						t.Fatalf("%s: TWO-COMMANDS: set %s lists %d files, want %d", name, s.ID, len(s.Files), len(want))
					}
					for _, w := range want {
						if !backedUp([]backup.Set{s}, filepath.Join(home, w.file), orig[w.file]) {
							t.Fatalf("%s: TWO-COMMANDS: set %s does not hold %s as it was", name, s.ID, w.file)
						}
					}
				}
				for _, r := range []int{rollbackFirst, 1 - rollbackFirst} {
					if _, err := j.Rollback(ids[r], backup.RollbackOptions{}); err != nil {
						t.Fatalf("%s: TWO-COMMANDS: rollback of command %d: %v", name, r+1, err)
					}
				}
				for _, f := range files {
					got, err := snapOf(filepath.Join(home, f))
					if err != nil {
						t.Fatal(err)
					}
					if got != orig[f] {
						t.Fatalf("%s: TWO-COMMANDS: after both rollbacks %s is %+v, want %+v", name, f, got, orig[f])
					}
				}
				creator := 0
				for _, w := range order {
					if strings.HasPrefix(w.file, "new/") {
						creator = w.run
						break
					}
				}
				left, err := os.ReadDir(filepath.Join(home, "new"))
				switch {
				case errors.Is(err, fs.ErrNotExist):
				case err != nil:
					t.Fatal(err)
				case len(left) > 0:
					t.Fatalf("%s: TWO-COMMANDS: the directory both commands wrote into still holds %d entries", name, len(left))
				case rollbackFirst != creator:
					t.Fatalf("%s: TWO-COMMANDS: the command that created the shared directory was rolled back last, and the directory is still there", name)
				}
				if err := os.RemoveAll(home); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
