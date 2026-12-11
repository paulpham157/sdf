package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

// planRollback decides, for every file of a set, whether it is already as it
// was before the set, can be put back, or has drifted. look reports what the
// entry's path resolves to now and that file's state.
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
		case sameContent(cur, e.After), e.Was != nil && sameContent(cur, *e.Was):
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
	if by, done := j.marker(id); done {
		return res, j.alreadyErr(id, by)
	}
	steps, err := planRollback(m, look)
	if err != nil {
		return res, fmt.Errorf("backup set %s was not rolled back: %w", id, err)
	}
	var drifts []Drift
	changes := 0
	for i := range steps {
		s := &steps[i]
		if s.kind == stepDrift {
			if !opt.Force {
				drifts = append(drifts, Drift{Path: s.entry.Path, Backup: j.fileView(id, s.entry).Backup, Reason: s.reason})
				continue
			}
			s.kind = forced(*s)
		}
		if s.kind != stepSkip {
			changes++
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
	if changes > 0 {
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
	_ = removeEmptyDirs(m.Dirs)
	rid, err := run.Close()
	if err != nil {
		return res, fmt.Errorf("backup set %s was rolled back, but its rollback set could not be closed: %w", id, err)
	}
	if rid != res.Rollback {
		res.Rollback = rid
		_ = writeAtomic(filepath.Join(j.setDir(id), markerName), []byte(rid), 0o600, os.Rename)
	}
	if m.RollbackOf != "" {
		j.unmark(SetID(m.RollbackOf), id)
	}
	return res, nil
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
