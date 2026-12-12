package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type RollbackOptions struct {
	// Force rolls back a file that changed after the set was written. Its
	// current bytes are kept in the rollback's own set.
	Force bool
	// Command is recorded on the rollback's own set.
	Command string
}

type RollbackResult struct {
	Set SetID
	// Rollback is the rollback's own set, "" when no file needed a change.
	Rollback SetID
	Restored []File
	Removed  []File
}

type Drift struct {
	Path   string
	Backup string
	Reason string
}

// DriftError lists every file that changed after the set was written. Nothing
// was rolled back.
type DriftError struct {
	Set   SetID
	Files []Drift
}

func (e *DriftError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "backup set %s was not rolled back: %d file(s) changed after sdf wrote them; no file was changed", e.Set, len(e.Files))
	for _, d := range e.Files {
		fmt.Fprintf(&b, "\n  %s %s", d.Path, d.Reason)
		if d.Backup != "" {
			fmt.Fprintf(&b, "; backup: %s", d.Backup)
		}
	}
	return b.String()
}

type stepKind int

const (
	stepSkip stepKind = iota
	stepRestore
	stepDelete
	stepDrift
)

type observed struct {
	Target string
	State  fileState
}

type step struct {
	entry  fileEntry
	kind   stepKind
	now    observed
	reason string
}

func planRollback(m manifest, look func(path string) (observed, error)) ([]step, error) {
	steps := make([]step, 0, len(m.Files))
	for _, e := range m.Files {
		obs, err := look(e.Path)
		if err != nil {
			return nil, err
		}
		s := step{entry: e, now: obs}
		cur := obs.State
		switch {
		case obs.Target != e.Target:
			s.kind, s.reason = stepDrift, "now resolves to "+obs.Target
		case cur == e.Before:
			s.kind = stepSkip
		case sameContent(cur, e.After), e.PrevAfter != nil && sameContent(cur, *e.PrevAfter):
			s.kind = stepDelete
			if e.Before.Exists {
				s.kind = stepRestore
			}
		case e.Pending:
			s.kind, s.reason = stepDrift, "was being changed by a command that did not finish"
		case !cur.Exists:
			s.kind, s.reason = stepDrift, "was deleted after sdf changed it"
		case !e.After.Exists:
			s.kind, s.reason = stepDrift, "was created again after sdf removed it"
		default:
			s.kind, s.reason = stepDrift, "was changed after sdf wrote it"
		}
		steps = append(steps, s)
	}
	return steps, nil
}

func sameContent(a, b fileState) bool {
	return a.Exists == b.Exists && a.SHA256 == b.SHA256
}

func forced(s step) stepKind {
	switch {
	case s.entry.Before.Exists:
		return stepRestore
	case s.now.State.Exists:
		return stepDelete
	default:
		return stepSkip
	}
}

func look(path string) (observed, error) {
	target, err := ResolveTarget(path)
	if err != nil {
		return observed{}, err
	}
	state, _, err := stateOf(target)
	if err != nil && !errors.Is(err, errNotRegular) {
		return observed{}, err
	}
	return observed{Target: target, State: state}, nil
}

// Rollback puts every file of set id back as it was before that set, or
// changes nothing. The rollback is itself a backup set, so it can be rolled
// back too.
func (j Journal) Rollback(id SetID, opt RollbackOptions) (RollbackResult, error) {
	res := RollbackResult{Set: id}
	if _, err := ParseSetID(string(id)); err != nil {
		return res, err
	}
	m, err := j.read(id)
	if err != nil {
		return res, err
	}
	if err := j.inUse(id); err != nil {
		return res, fmt.Errorf("%w; it was not rolled back", err)
	}
	if by, done := j.marker(id); done {
		if !j.wasPruned(by) {
			return res, j.alreadyErr(id, by)
		}
		if err := os.Remove(filepath.Join(j.setDir(id), markerName)); err != nil {
			return res, err
		}
	}
	steps, err := planRollback(m, look)
	if err != nil {
		return res, fmt.Errorf("backup set %s was not rolled back: %w", id, err)
	}
	usage, err := j.usageExcept(id)
	if err != nil {
		return res, fmt.Errorf("backup set %s was not rolled back: %w", id, err)
	}
	var drifts []Drift
	changes := 0
	for i := range steps {
		s := &steps[i]
		if s.kind == stepDrift {
			if isSymlink(s.entry.Target) {
				s.reason = "was replaced by a symlink, which --force does not write through; move the link away, or copy the backup by hand"
			} else if opt.Force {
				if s.now.Target != s.entry.Target {
					written, _, err := stateOf(s.entry.Target)
					if err != nil && !errors.Is(err, errNotRegular) {
						return res, fmt.Errorf("backup set %s was not rolled back: %w", id, err)
					}
					s.now.State = written
				}
				s.kind = forced(*s)
			}
		}
		if s.kind == stepDrift {
			drifts = append(drifts, Drift{Path: s.entry.Path, Backup: j.fileView(id, s.entry).Backup, Reason: s.reason})
			continue
		}
		if s.kind == stepDelete && !s.entry.Before.Exists && (usage.used[s.entry.Target] || usage.used[s.entry.Path]) {
			s.kind = stepSkip
		}
		if s.kind != stepSkip {
			changes++
		}
	}
	removing := usage.pathsToDrop(m.Uses)
	if !opt.Force {
		for _, path := range removing {
			reason, err := usage.drifted(path)
			if err != nil {
				return res, fmt.Errorf("backup set %s was not rolled back: %w", id, err)
			}
			if reason != "" {
				drifts = append(drifts, Drift{Path: path, Reason: reason})
			}
		}
	}
	if len(drifts) > 0 {
		return res, &DriftError{Set: id, Files: drifts}
	}
	bodies := make(map[int][]byte)
	for i, s := range steps {
		if s.kind != stepRestore {
			continue
		}
		copyPath := j.fileView(id, s.entry).Backup
		body, err := os.ReadFile(copyPath)
		if err != nil || digest(body) != s.entry.Before.SHA256 {
			return res, fmt.Errorf("backup set %s was not rolled back: the copy of %s (%s) is missing or damaged; no file was changed", id, s.entry.Path, copyPath)
		}
		bodies[i] = body
	}

	run := j.Begin(opt.Command)
	run.m.RollbackOf = string(id)
	if changes > 0 || len(removing) > 0 {
		if err := run.open(); err != nil {
			return res, fmt.Errorf("cannot back up the files of set %s before rolling it back: %w; no file was changed", id, err)
		}
		res.Rollback = SetID(run.m.ID)
	}
	if err := writePrivate(filepath.Join(j.setDir(id), markerName), []byte(res.Rollback)); err != nil {
		_, _ = run.Close()
		if errors.Is(err, fs.ErrExist) {
			by, _ := j.marker(id)
			return RollbackResult{Set: id}, j.alreadyErr(id, by)
		}
		return RollbackResult{Set: id}, err
	}

	if run.dir != "" {
		if err := run.remakeDirs(m.RemovedDirs); err != nil {
			return RollbackResult{Set: id}, j.abandon(id, run, err)
		}
	}
	for i, s := range steps {
		f := j.fileView(id, s.entry)
		var err error
		switch s.kind {
		case stepRestore:
			dest := s.entry.Path
			if s.now.Target != s.entry.Target {
				dest = s.entry.Target
			}
			_, err = run.Write(Write{Path: dest, Body: bodies[i], Mode: fs.FileMode(s.entry.Before.Mode), Exact: true})
			res.Restored = append(res.Restored, f)
		case stepDelete:
			err = run.Remove(s.entry.Target)
			res.Removed = append(res.Removed, f)
		}
		if err != nil {
			return RollbackResult{Set: id}, j.abandon(id, run, err)
		}
	}
	if err := j.dropUnused(run, &res, removing, usage.dirs); err != nil {
		return RollbackResult{Set: id}, j.abandon(id, run, err)
	}
	for i := len(m.Dirs) - 1; i >= 0; i-- {
		_ = run.RemoveDir(m.Dirs[i])
	}
	rid, err := run.Close()
	if err != nil {
		return res, fmt.Errorf("backup set %s was rolled back, but its rollback set could not be closed: %w", id, err)
	}
	if rid != res.Rollback {
		res.Rollback = rid
		_ = writeAtomic(filepath.Join(j.setDir(id), markerName), []byte(rid), 0o600, os.Rename)
	}
	j.markChain(m, id, res.Rollback)
	return res, nil
}

// markChain follows the sets a rolled-back rollback stood on. Rolling back
// set undone, itself a rollback, puts the set it undid in effect again; if
// that one is a rollback too, the set under it is rolled back once more, by
// this rollback, and so on in turn.
func (j Journal) markChain(m manifest, undone, by SetID) {
	inEffect := true
	for range 64 {
		of := SetID(m.RollbackOf)
		if of == "" {
			return
		}
		if inEffect {
			j.unmark(of, undone)
		} else {
			_ = writePrivate(filepath.Join(j.setDir(of), markerName), []byte(by))
		}
		next, err := j.read(of)
		if err != nil {
			return
		}
		m, inEffect = next, !inEffect
	}
}

// journalUsage is how the other sets in the journal relate to a path.
// used is a file some other set that is still in effect kept without
// changing it. owned is a file some other set that is still in effect
// wrote and has not removed. created is a file some set, including a
// rolled-back one, created. wrote is the last state some set left a file
// in. dirs are directories some set created.
type journalUsage struct {
	used    map[string]bool
	owned   map[string]bool
	created map[string]bool
	wrote   map[string]fileState
	dirs    map[string]struct{}
}

func markUsage(dst map[string]bool, paths ...string) {
	for _, path := range paths {
		if path != "" {
			dst[path] = true
		}
	}
}

func (j Journal) usageExcept(self SetID) (journalUsage, error) {
	ids, err := j.ids()
	if err != nil {
		return journalUsage{}, err
	}
	slices.SortFunc(ids, compareIDs)
	u := journalUsage{
		used:    map[string]bool{},
		owned:   map[string]bool{},
		created: map[string]bool{},
		wrote:   map[string]fileState{},
		dirs:    map[string]struct{}{},
	}
	for _, id := range ids {
		m, err := j.read(id)
		if err != nil {
			continue
		}
		for _, dir := range m.Dirs {
			u.dirs[dir] = struct{}{}
		}
		for _, e := range m.Files {
			if !e.Before.Exists {
				markUsage(u.created, e.Path, e.Target)
			}
			if !e.Pending {
				u.wrote[e.Path], u.wrote[e.Target] = e.After, e.After
			}
		}
		if id == self {
			continue
		}
		if _, rolled := j.marker(id); rolled {
			continue
		}
		for _, e := range m.Files {
			if e.action() == ActionRemoved {
				continue
			}
			markUsage(u.owned, e.Path, e.Target)
		}
		markUsage(u.used, m.Uses...)
	}
	return u, nil
}

// drifted says why a shared file a rollback would remove no longer holds what
// sdf last wrote there. It is "" when the file holds those bytes or is gone.
func (u journalUsage) drifted(path string) (string, error) {
	now, _, err := stateOf(path)
	if errors.Is(err, errNotRegular) {
		return "is no longer a regular file", nil
	}
	if err != nil {
		return "", err
	}
	if !now.Exists {
		return "", nil
	}
	if wrote, ok := u.wrote[path]; !ok || !wrote.Exists || wrote.SHA256 != now.SHA256 {
		return "was changed after sdf wrote it", nil
	}
	return "", nil
}

func (u journalUsage) pathsToDrop(uses []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, path := range uses {
		if path == "" || seen[path] || u.used[path] || u.owned[path] || !u.created[path] {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	return out
}

// dropUnused removes skill files this set kept using once no set still in
// effect uses them and some set created them. Empty directories those sets
// created go with the files. A file the user already had is left alone.
func (j Journal) dropUnused(run *Run, res *RollbackResult, paths []string, dirs map[string]struct{}) error {
	if len(paths) == 0 {
		return nil
	}
	var parents []string
	seen := map[string]bool{}
	for _, path := range paths {
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := run.Remove(path); err != nil {
			return err
		}
		res.Removed = append(res.Removed, File{Path: path, Target: path, Action: ActionRemoved})
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			if _, ok := dirs[dir]; !ok || seen[dir] {
				break
			}
			seen[dir] = true
			parents = append(parents, dir)
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	slices.SortFunc(parents, func(a, b string) int { return len(b) - len(a) })
	for _, dir := range parents {
		if err := run.RemoveDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// wasPruned reports whether the rollback set a marker names is gone from the
// journal. That rollback may have been pruned before it finished, so the
// marked set can be rolled back again.
func (j Journal) wasPruned(by SetID) bool {
	if _, err := ParseSetID(string(by)); err != nil {
		return false
	}
	_, err := os.Lstat(j.setDir(by))
	return errors.Is(err, fs.ErrNotExist)
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

func (j Journal) abandon(id SetID, run *Run, cause error) error {
	undoErr := run.UndoSince(Mark{})
	left, _ := run.Close()
	_ = os.Remove(filepath.Join(j.setDir(id), markerName))
	if undoErr != nil {
		return fmt.Errorf("backup set %s was not rolled back: %w; putting back the files it had changed also failed (%v); backup set %s holds them", id, cause, undoErr, left)
	}
	return fmt.Errorf("backup set %s was not rolled back: %w", id, cause)
}

func (j Journal) unmark(of, by SetID) {
	if marked, ok := j.marker(of); ok && marked == by {
		_ = os.Remove(filepath.Join(j.setDir(of), markerName))
	}
}

func (j Journal) alreadyErr(id, by SetID) error {
	if by == "" {
		return fmt.Errorf("backup set %s was already rolled back", id)
	}
	if m, err := j.read(by); err == nil && !m.Closed {
		return fmt.Errorf("backup set %s is being rolled back by set %s, or that rollback was interrupted; if it was interrupted, run `sdf rollback %s` first", id, by, by)
	}
	return fmt.Errorf("backup set %s was already rolled back (by %s)", id, by)
}
