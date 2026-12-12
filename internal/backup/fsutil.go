package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
)

var RenameFile = os.Rename

var syncFile = (*os.File).Sync

var errNotRegular = errors.New("not a regular file")

func digest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// ResolveTarget follows path's symlinks by hand, so a link to a file that
// does not exist yet (a stow-style dotfile) resolves to the file to create.
// A link is walked as the kernel walks it, from the link's directory one
// component at a time: a ".." after a symlinked directory, in the path or in
// the link, leaves the directory that symlink leads to. A ".." that the
// kernel cannot apply because a directory on the way does not exist is
// refused; it is not cancelled as text. The result is a clean path, kept as
// spelled when that names the same file.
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
			link = filepath.Dir(current) + string(filepath.Separator) + link
		}
		real, err := realPath(link)
		if err != nil {
			return "", refuseDanglingDotDot(path, err)
		}
		current = real
		cleaned := filepath.Clean(link)
		if other, oerr := realPath(cleaned); oerr == nil && other == real {
			current = cleaned
		}
	}
	return "", fmt.Errorf("%s is a symlink loop (or a chain of more than 40 links); fix or remove the link and rerun; it was not changed", path)
}

type missingDirError struct{ Dir string }

func (e *missingDirError) Error() string { return e.Dir + " " + e.why() }

// why says what the kernel finds at Dir instead of a directory it can enter.
func (e *missingDirError) why() string {
	info, err := os.Lstat(e.Dir)
	switch {
	case err != nil:
		return "does not exist"
	case info.Mode()&fs.ModeSymlink != 0:
		return "is a symlink that does not lead to a directory"
	case !info.IsDir():
		return "is not a directory"
	default:
		return "cannot be entered"
	}
}

func refuseDanglingDotDot(link string, err error) error {
	var missing *missingDirError
	if errors.As(err, &missing) {
		return fmt.Errorf("%s is a symlink through %s, which %s; the kernel does not follow this link; it was not changed", link, missing.Dir, missing.why())
	}
	return err
}

// realPath resolves the longest part of path that exists the way the kernel
// does, each ".." applied to the directory a symlink led to, and joins the
// rest on as spelled. filepath.Join would cancel "nodir/.." before nodir is
// known to exist, so a ".." in the part that does not exist is an error.
// The walk up cuts path at its last separator instead of using filepath.Dir.
func realPath(path string) (string, error) {
	missing := ""
	for {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			if dir, ok := dotDotInMissing(path, missing); ok {
				return "", &missingDirError{Dir: dir}
			}
			return filepath.Join(real, missing), nil
		}
		i := len(path) - 1
		for i > 0 && !os.IsPathSeparator(path[i]) {
			i--
		}
		if i <= len(filepath.VolumeName(path)) {
			if dir, ok := dotDotInMissing(path, missing); ok {
				return "", &missingDirError{Dir: dir}
			}
			return filepath.Join(path, missing), nil
		}
		missing = prefixComponent(path[i+1:], missing)
		path = path[:i]
	}
}

func prefixComponent(component, missing string) string {
	if missing == "" {
		return component
	}
	return component + string(filepath.Separator) + missing
}

// dotDotInMissing reports the first missing directory when the not-yet-existing
// suffix walks through ".." . The kernel refuses that path.
func dotDotInMissing(prefix, missing string) (string, bool) {
	sawDotDot := false
	for _, p := range splitComponents(missing) {
		if p == ".." {
			sawDotDot = true
			break
		}
	}
	if !sawDotDot {
		return "", false
	}
	for _, p := range splitComponents(missing) {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return prefix, true
		}
		return filepath.Join(prefix, p), true
	}
	return prefix, true
}

func splitComponents(path string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(path); i++ {
		if i == len(path) || os.IsPathSeparator(path[i]) {
			if i > start {
				out = append(out, path[start:i])
			}
			start = i + 1
		}
	}
	return out
}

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

func refuseReadOnly(path, target string, perm fs.FileMode) error {
	if perm&0o222 == 0 {
		return fmt.Errorf("%s is read-only (mode %04o); it was not changed", path, perm)
	}
	f, err := os.OpenFile(target, os.O_WRONLY, 0)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return fmt.Errorf("%s is not writable (%v); it was not changed", path, err)
	}
	return f.Close()
}

// probeUmask reads the process umask without changing it: a directory made
// with mode 0777 inside dir keeps every bit the umask does not clear.
func probeUmask(dir string) (fs.FileMode, error) {
	probe := filepath.Join(dir, fmt.Sprintf(".umask-%d-%d", os.Getpid(), rand.Uint64()))
	if err := os.Mkdir(probe, 0o777); err != nil {
		return 0, err
	}
	info, err := os.Lstat(probe)
	_ = os.Remove(probe)
	if err != nil {
		return 0, err
	}
	return 0o777 &^ info.Mode().Perm(), nil
}

// os.Mkdir applies the umask, so Chmod pins 0700.
func mkdirPrivate(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func ensureJournal(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := mkdirPrivate(dir); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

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

// removeEmptyDir removes dir when it is an empty directory. A directory that
// is missing or not empty, or a path that is not a directory, is left alone
// without an error.
func removeEmptyDir(dir string) error {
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

func existing(dirs []string) []string {
	var kept []string
	for _, dir := range dirs {
		if _, err := os.Lstat(dir); err == nil {
			kept = append(kept, dir)
		}
	}
	return kept
}

func removeEmptyDirs(dirs []string) error {
	var first error
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := removeEmptyDir(dirs[i]); err != nil && first == nil {
			first = err
		}
	}
	return first
}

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
