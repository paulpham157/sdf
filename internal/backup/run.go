package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/version"
)

type Write struct {
	Path string
	Body []byte
	// Mode is the permission bits of a new file; 0 means 0600.
	Mode fs.FileMode
	// Exact also sets Mode on an existing file.
	Exact bool
	// Umask applies the process umask to the Mode of a new file, as
	// os.WriteFile does.
	Umask bool
	// DirMode is used for the parent directories this write creates; 0 means
	// 0700.
	DirMode fs.FileMode
}

type Change struct {
	Target string
	// Changed is false when the file already had these bytes (and mode, when
	// Exact). Nothing was recorded then.
	Changed bool
	Created bool
}

// Run records the changes of one sdf command in one backup set. The set is
// opened by the first change, so a run that changes nothing leaves nothing
// in the journal. While the set is open this process holds an advisory lock
// in the set directory; the kernel releases it if the process dies. A Run
// is used from one goroutine.
type Run struct {
	journal Journal
	m       manifest
	dir     string
	hold    *holdFile
	seq     int
	ops     int
	copies  int
	umask   *fs.FileMode
}

type Mark struct {
	seq  int
	ops  int
	dirs int
}

func (j Journal) Begin(command string) *Run {
	return &Run{journal: j, m: manifest{Command: command}}
}

func (r *Run) SetLabel(label string) {
	r.m.Label = label
}

func (r *Run) Journal() Journal {
	return r.journal
}

func (r *Run) Command() string {
	return r.m.Command
}

func (r *Run) Mark() Mark {
	return Mark{seq: r.seq, ops: r.ops, dirs: len(r.m.Dirs)}
}

// Write backs up the file at w.Path, records the change, then replaces the
// file atomically. A symlinked path is written through and stays a link. The
// mode of an existing file is kept unless w.Exact. An existing file that
// this process cannot open for writing is refused. When the backup cannot be
// made, or the write fails, the file is left as it was.
func (r *Run) Write(w Write) (Change, error) {
	path, err := filepath.Abs(w.Path)
	if err != nil {
		return Change{}, err
	}
	target, err := ResolveTarget(path)
	if err != nil {
		return Change{}, err
	}
	before, body, err := stateOf(target)
	if err != nil {
		return Change{}, fmt.Errorf("%w; it was not changed", err)
	}
	mode := w.Mode.Perm()
	if mode == 0 {
		mode = 0o600
	}
	if before.Exists && !w.Exact {
		mode = fs.FileMode(before.Mode)
	}
	change := Change{Target: target}
	if before.Exists && bytes.Equal(body, w.Body) && fs.FileMode(before.Mode) == mode {
		return change, nil
	}
	if before.Exists {
		if err := refuseReadOnly(path, target, fs.FileMode(before.Mode)); err != nil {
			return change, err
		}
	} else if w.Umask {
		mask, err := r.processUmask()
		if err != nil {
			return change, backupErr(path, err)
		}
		mode &^= mask
	}
	dirs, err := missingDirs(filepath.Dir(target))
	if err != nil {
		return change, fmt.Errorf("%w; %s was not changed", err, path)
	}
	after := fileState{Exists: true, SHA256: digest(w.Body), Mode: uint32(mode)}
	err = r.change(path, target, before, body, after, dirs, func() error {
		if err := makeDirs(dirs, w.DirMode); err != nil {
			return err
		}
		return writeAtomic(target, w.Body, mode, RenameFile)
	})
	if err != nil {
		return change, err
	}
	change.Changed, change.Created = true, !before.Exists
	return change, nil
}

// Remove backs up and records the regular file at path, then removes it. A
// symlink is not followed and is refused. A missing file is not an error.
func (r *Run) Remove(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file; it was not removed", path)
	}
	before, body, err := stateOf(path)
	if err != nil {
		return err
	}
	return r.change(path, path, before, body, fileState{}, nil, func() error {
		return os.Remove(path)
	})
}

// External runs fn, another program that may write any of paths. Every
// existing candidate is backed up before fn runs; afterwards a candidate fn
// did not change is dropped from the set.
func (r *Run) External(paths []string, fn func() error) error {
	if len(paths) == 0 {
		return fn()
	}
	type candidate struct{ path, target string }
	cands := make([]candidate, 0, len(paths))
	for _, p := range paths {
		path, err := filepath.Abs(p)
		if err != nil {
			return err
		}
		target, err := ResolveTarget(path)
		if err != nil {
			return err
		}
		cands = append(cands, candidate{path, target})
	}
	if err := r.open(); err != nil {
		return backupErr(strings.Join(paths, ", "), err)
	}
	prevFiles, prevDirs := slices.Clone(r.m.Files), len(r.m.Dirs)
	var copies []string
	for _, c := range cands {
		before, body, err := stateOf(c.target)
		i, copied := -1, ""
		if err == nil {
			i, copied, err = r.entry(c.path, c.target, before, body)
		}
		var dirs []string
		if err == nil {
			dirs, err = missingDirs(filepath.Dir(c.target))
		}
		if err != nil {
			r.takeBack(prevFiles, prevDirs, copies...)
			return backupErr(c.path, err)
		}
		if copied != "" {
			copies = append(copies, copied)
		}
		r.m.Files[i].After, r.m.Files[i].Pending = before, true
		for _, dir := range dirs {
			if !slices.Contains(r.m.Dirs, dir) {
				r.m.Dirs = append(r.m.Dirs, dir)
			}
		}
	}
	if err := r.persist(); err != nil {
		r.takeBack(prevFiles, prevDirs, copies...)
		return backupErr(strings.Join(paths, ", "), err)
	}
	runErr := fn()
	var readErr error
	r.m.Dirs = append(r.m.Dirs[:prevDirs], existing(r.m.Dirs[prevDirs:])...)
	for _, c := range cands {
		i := r.find(c.target)
		if now, err := ResolveTarget(c.path); err != nil || now != c.target {
			readErr = firstErr(readErr, fmt.Errorf("%s no longer leads to %s; the copy of that file is kept in the backup set", c.path, c.target))
			continue
		}
		after, _, err := stateOf(c.target)
		if err != nil {
			readErr = firstErr(readErr, fmt.Errorf("cannot record what changed in %s: %w", c.path, err))
			continue
		}
		r.m.Files[i].After, r.m.Files[i].Pending = after, false
	}
	r.dropNoOps()
	persistErr := r.persist()
	r.discardIfEmpty()
	return firstErr(runErr, firstErr(readErr, persistErr))
}

// RemoveDir removes the directory at path when it is empty and records it
// with its mode, so a rollback of this set makes it again. A directory that
// is missing or not empty, or a path that is not a directory, is left alone
// without an error.
func (r *Run) RemoveDir(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
		return nil
	}
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) > 0 {
		return err
	}
	if r.dir == "" {
		return removeEmptyDir(path)
	}
	prev := slices.Clone(r.m.RemovedDirs)
	r.m.RemovedDirs = append(r.m.RemovedDirs, removedDir{Path: path, Mode: uint32(info.Mode().Perm())})
	if err := r.persist(); err != nil {
		r.m.RemovedDirs = prev
		return backupErr(path, err)
	}
	if err := removeEmptyDir(path); err != nil {
		r.m.RemovedDirs = prev
		_ = r.persist()
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		r.m.RemovedDirs = prev
		return r.persist()
	}
	return nil
}

// remakeDirs makes the directories a rolled-back set removed, each with the
// mode it had, and records them as directories this run created.
func (r *Run) remakeDirs(removed []removedDir) error {
	parentsFirst := slices.Clone(removed)
	slices.SortStableFunc(parentsFirst, func(a, b removedDir) int { return len(a.Path) - len(b.Path) })
	for _, d := range parentsFirst {
		if _, err := os.Lstat(d.Path); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		parents, err := missingDirs(filepath.Dir(d.Path))
		if err != nil {
			return err
		}
		prev := len(r.m.Dirs)
		r.m.Dirs = append(append(r.m.Dirs, parents...), d.Path)
		if err := r.persist(); err != nil {
			r.m.Dirs = r.m.Dirs[:prev]
			return backupErr(d.Path, err)
		}
		if err := makeDirs(parents, 0); err != nil {
			return err
		}
		if err := os.Mkdir(d.Path, fs.FileMode(d.Mode)); err != nil {
			return err
		}
		if err := os.Chmod(d.Path, fs.FileMode(d.Mode)); err != nil {
			return err
		}
	}
	return nil
}

func (r *Run) processUmask() (fs.FileMode, error) {
	if r.umask != nil {
		return *r.umask, nil
	}
	if err := ensureJournal(r.journal.dir); err != nil {
		return 0, err
	}
	mask, err := probeUmask(r.journal.dir)
	if err != nil {
		return 0, err
	}
	r.umask = &mask
	return mask, nil
}

func firstErr(first, next error) error {
	if first != nil {
		return first
	}
	return next
}

// UndoSince puts back every file first changed after m, newest first: a
// copy is written back with its old mode, a created file is removed. The
// directories created after m are removed when empty. A file that cannot be
// put back stays in the set, and the first such error is returned. A file
// changed both before and after m has no copy of its bytes at m: it is left
// as it is and named in the error.
func (r *Run) UndoSince(m Mark) error {
	if r.dir == "" {
		return nil
	}
	var first error
	keep := make([]bool, len(r.m.Files))
	for i := len(r.m.Files) - 1; i >= 0; i-- {
		e := r.m.Files[i]
		if e.seq < m.seq {
			keep[i] = true
			if e.lastOp >= m.ops {
				first = firstErr(first, fmt.Errorf("%s was changed twice by this command and is left as it is now; the backup set holds it as it was before the command", e.Path))
			}
			continue
		}
		if err := r.undo(e); err != nil {
			keep[i] = true
			first = firstErr(first, err)
			continue
		}
		if e.Copy != "" {
			_ = os.Remove(r.copyPath(e.Copy))
		}
	}
	var files []fileEntry
	for i, e := range r.m.Files {
		if keep[i] {
			files = append(files, e)
		}
	}
	r.m.Files = files
	from := min(m.dirs, len(r.m.Dirs))
	first = firstErr(first, removeEmptyDirs(r.m.Dirs[from:]))
	r.m.Dirs = append(r.m.Dirs[:from], existing(r.m.Dirs[from:])...)
	first = firstErr(first, r.persist())
	r.discardIfEmpty()
	return first
}

func (r *Run) undo(e fileEntry) error {
	if !e.Before.Exists {
		if err := os.Remove(e.Target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	body, err := os.ReadFile(r.copyPath(e.Copy))
	if err != nil {
		return err
	}
	return writeAtomic(e.Target, body, fs.FileMode(e.Before.Mode), os.Rename)
}

// Close marks the set complete and returns its id, or "" when the run
// changed no file (its set, if one was opened, is removed).
func (r *Run) Close() (SetID, error) {
	if r.dir == "" {
		return "", nil
	}
	r.dropNoOps()
	if len(r.m.Files) == 0 {
		r.discard()
		return "", nil
	}
	r.m.Closed = true
	if err := r.persist(); err != nil {
		r.m.Closed = false
		return "", err
	}
	id := SetID(r.m.ID)
	r.reset()
	return id, nil
}

func (r *Run) change(path, target string, before fileState, body []byte, after fileState, dirs []string, apply func() error) error {
	if err := r.open(); err != nil {
		return backupErr(path, err)
	}
	prevFiles, prevDirs := slices.Clone(r.m.Files), len(r.m.Dirs)
	i, copied, err := r.entry(path, target, before, body)
	if err != nil {
		r.discardIfEmpty()
		return backupErr(path, err)
	}
	r.m.Files[i].After, r.m.Files[i].PrevAfter = after, nil
	if before != r.m.Files[i].Before {
		r.m.Files[i].PrevAfter = &before
	}
	r.m.Dirs = append(r.m.Dirs, dirs...)
	if err := r.persist(); err != nil {
		r.takeBack(prevFiles, prevDirs, copied)
		return backupErr(path, err)
	}
	if err := apply(); err != nil {
		_ = removeEmptyDirs(dirs)
		r.takeBack(prevFiles, prevDirs, copied)
		return fmt.Errorf("%s: %w; it was not changed", path, err)
	}
	r.m.Files[i].PrevAfter = nil
	return nil
}

func (r *Run) entry(path, target string, before fileState, body []byte) (int, string, error) {
	if i := r.find(target); i >= 0 {
		r.m.Files[i].lastOp = r.ops
		r.ops++
		return i, "", nil
	}
	e := fileEntry{Path: path, Target: target, Before: before, After: before, seq: r.seq, lastOp: r.ops}
	r.ops++
	if before.Exists {
		r.copies++
		e.Copy = fmt.Sprintf("%s/%04d-%s", filesDir, r.copies, strings.ToValidUTF8(filepath.Base(target), "_"))
		if err := writePrivate(r.copyPath(e.Copy), body); err != nil {
			return -1, "", err
		}
	}
	r.seq++
	r.m.Files = append(r.m.Files, e)
	return len(r.m.Files) - 1, e.Copy, nil
}

func (r *Run) find(target string) int {
	return slices.IndexFunc(r.m.Files, func(e fileEntry) bool { return e.Target == target })
}

func (r *Run) takeBack(files []fileEntry, dirs int, copies ...string) {
	r.m.Files, r.m.Dirs = files, r.m.Dirs[:dirs]
	for _, c := range copies {
		if c != "" {
			_ = os.Remove(r.copyPath(c))
		}
	}
	_ = r.persist()
	r.discardIfEmpty()
}

func (r *Run) dropNoOps() {
	var files []fileEntry
	for _, e := range r.m.Files {
		if !e.Pending && e.Before == e.After {
			if e.Copy != "" {
				_ = os.Remove(r.copyPath(e.Copy))
			}
			continue
		}
		files = append(files, e)
	}
	r.m.Files = files
}

func (r *Run) open() error {
	if r.dir != "" {
		return nil
	}
	if err := ensureJournal(r.journal.dir); err != nil {
		return err
	}
	at := now().UTC().Truncate(time.Second)
	id, dir, err := r.journal.claim(at)
	if err != nil {
		return err
	}
	r.dir = dir
	if err := r.takeHold(); err != nil {
		r.discard()
		return err
	}
	r.m.ID, r.m.Time, r.m.Version = string(id), at.Format(time.RFC3339), version.Get().Version
	if err := mkdirPrivate(filepath.Join(dir, filesDir)); err != nil {
		r.discard()
		return err
	}
	if err := r.persist(); err != nil {
		r.discard()
		return err
	}
	return nil
}

func (r *Run) persist() error {
	body, err := json.MarshalIndent(r.m.withPaths(wirePath), "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(r.dir, manifestName), append(body, '\n'), 0o600, os.Rename)
}

func (r *Run) discardIfEmpty() {
	if r.dir != "" && len(r.m.Files) == 0 {
		r.discard()
	}
}

func (r *Run) discard() {
	r.releaseHold()
	if r.dir != "" {
		_ = os.RemoveAll(r.dir)
	}
	r.reset()
}

func (r *Run) reset() {
	r.releaseHold()
	r.dir, r.copies = "", 0
	r.m = manifest{Command: r.m.Command, Label: r.m.Label, RollbackOf: r.m.RollbackOf}
}

// Use records paths this command depends on and did not change, such as a
// skill copy an earlier command created and this one kept. Close drops the
// record when the command changed no file. Rollback of a set that created
// those paths leaves them while a set that is not rolled back still uses
// them, and removes them with the last such set.
func (r *Run) Use(targets ...string) error {
	added := false
	for _, target := range targets {
		if target == "" || slices.Contains(r.m.Uses, target) {
			continue
		}
		r.m.Uses = append(r.m.Uses, target)
		added = true
	}
	if !added || r.dir == "" {
		return nil
	}
	return r.persist()
}

func (r *Run) copyPath(rel string) string {
	return filepath.Join(r.dir, filepath.FromSlash(rel))
}

func backupErr(path string, err error) error {
	return fmt.Errorf("cannot back up %s: %w; it was not changed", path, err)
}
