package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// holdName is the advisory lock for one open backup set. The file stays in
// the set after the command finishes; the lock does not. A crash closes the
// process's file descriptors, so the kernel releases the lock without a
// recorded pid to go stale.
const holdName = "hold"

var errHeld = errors.New("backup set lock is held")

// holdFile is one process's lock on a set. close is safe to call twice.
type holdFile struct {
	f      *os.File
	closed bool
}

var (
	holdMu sync.Mutex
	holds  []*holdFile
)

func (h *holdFile) close() {
	if h == nil {
		return
	}
	holdMu.Lock()
	if h.closed {
		holdMu.Unlock()
		return
	}
	h.closed = true
	kept := holds[:0]
	for _, held := range holds {
		if held != h {
			kept = append(kept, held)
		}
	}
	holds = kept
	holdMu.Unlock()
	_ = h.f.Close()
}

func trackHold(h *holdFile) {
	holdMu.Lock()
	holds = append(holds, h)
	holdMu.Unlock()
}

// ReleaseProcessHolds closes every set lock this process still holds. A
// crash test calls it after a recovered panic: the kernel would have
// released these locks when the process died, and a panic does not.
func ReleaseProcessHolds() { releaseProcessHolds() }

func releaseProcessHolds() {
	holdMu.Lock()
	files := holds
	holds = nil
	holdMu.Unlock()
	for _, h := range files {
		h.close()
	}
}

func (r *Run) takeHold() error {
	f, err := os.OpenFile(filepath.Join(r.dir, holdName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return err
	}
	if err := lockExclusive(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return err
	}
	h := &holdFile{f: f}
	trackHold(h)
	r.hold = h
	return nil
}

func (r *Run) releaseHold() {
	if r.hold == nil {
		return
	}
	r.hold.close()
	r.hold = nil
}

// inUse reports that the command which opened id still holds its lock.
func (j Journal) inUse(id SetID) error {
	held, err := holdHeld(filepath.Join(j.setDir(id), holdName))
	if err != nil || !held {
		return err
	}
	command := "a command"
	if m, err := j.read(id); err == nil && m.Command != "" {
		command = m.Command
	}
	return fmt.Errorf("backup set %s is in use by %s, which is still running", id, command)
}

func (j Journal) refuseInUse(ids []SetID) error {
	for _, id := range ids {
		if err := j.inUse(id); err != nil {
			return fmt.Errorf("%w; it was not pruned", err)
		}
	}
	return nil
}

// holdHeld reports whether a process other than this check holds path's
// lock. Acquiring the lock means nobody held it; the check drops it again.
func holdHeld(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	err = lockExclusive(f)
	closeErr := f.Close()
	if errors.Is(err, errHeld) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, closeErr
}
