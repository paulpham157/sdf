package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// RenameFile moves a finished temp file over a user file. Tests replace it to
// fail a write after the backup is taken.
var RenameFile = os.Rename

// syncFile flushes a file or directory to disk. Tests that play thousands of
// scenarios replace it, because they check ordering and not durability.
var syncFile = (*os.File).Sync

var errNotRegular = errors.New("not a regular file")

func digest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// ResolveTarget follows path's symlinks by hand, so a link to a file that
// does not exist yet (a stow-style dotfile) resolves to the file to create.
// A relative link is read relative to the link's directory.
func ResolveTarget(path string) (string, error) {
	current := path
	for range 40 {
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return current, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return current, nil
		}
		link, err := os.Readlink(current)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(current), link)
		}
		current = link
	}
	return "", fmt.Errorf("%s is a symlink loop (or a chain of more than 40 links); fix or remove the link and rerun; it was not changed", path)
}

// stateOf reads a resolved file. A missing file is a state, not an error.
func stateOf(target string) (fileState, []byte, error) {
	info, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil, nil
	}
	if err != nil {
		return fileState{}, nil, err
	}
	if !info.Mode().IsRegular() {
		return fileState{Exists: true}, nil, fmt.Errorf("%s: %w", target, errNotRegular)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		return fileState{}, nil, err
	}
	return fileState{Exists: true, SHA256: digest(body), Mode: uint32(info.Mode().Perm())}, body, nil
}

// mkdirPrivate creates dir and then sets 0700 explicitly, so the umask can
// neither widen nor narrow it. An existing dir is left as it is.
func mkdirPrivate(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// ensureJournal creates the journal directory. Its parent, ~/.sdf, gets the
// mode sdf install gives it; only the journal itself is private.
func ensureJournal(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := mkdirPrivate(dir); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// missingDirs lists the directories above a file that do not exist yet, top
// down.
func missingDirs(dir string) ([]string, error) {
	var missing []string
	for {
		_, err := os.Lstat(dir)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	for i, k := 0, len(missing)-1; i < k; i, k = i+1, k-1 {
		missing[i], missing[k] = missing[k], missing[i]
	}
	return missing, nil
}

func makeDirs(dirs []string, mode fs.FileMode) error {
	if mode == 0 {
		mode = 0o700
	}
	for _, dir := range dirs {
		if err := os.Mkdir(dir, mode); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// RemoveEmptyDir removes dir when it is an empty directory. A directory that
// is missing or not empty, or a path that is not a directory, is left alone
// without an error.
func RemoveEmptyDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	err = os.Remove(dir)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if entries, rerr := os.ReadDir(dir); rerr == nil && len(entries) > 0 {
		return nil
	}
	return err
}

func removeEmptyDirs(dirs []string) error {
	var first error
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := RemoveEmptyDir(dirs[i]); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// writeAtomic replaces target through a temp file in its directory. mode is
// set with chmod, so the umask does not apply. The owner and group of an
// existing target are kept when the process may set them.
func writeAtomic(target string, body []byte, mode fs.FileMode, rename func(string, string) error) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".sdf-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(body); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(mode); err != nil {
		return fail(err)
	}
	keepOwner(tmp, target)
	if err := syncFile(tmp); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	syncDir(dir)
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = syncFile(d)
		_ = d.Close()
	}
}

// writePrivate creates a new 0600 file that must not exist yet.
func writePrivate(path string, body []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := f.Write(body); err != nil {
		return fail(err)
	}
	if err := syncFile(f); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}
