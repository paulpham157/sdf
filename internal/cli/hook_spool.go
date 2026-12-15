package cli

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// hookSpoolMaxBytes is the spool cap when SDF_HOOK_SPOOL_MAX_BYTES is
// unset. A positive integer in that variable is the test cap. It is not
// user configuration.
const hookSpoolMaxBytes int64 = 256 << 20

// hookSpoolTTL is how long a spooled file is kept. A file whose mtime is
// older than this is removed on the next spool.
const hookSpoolTTL = 7 * 24 * time.Hour

// hookSpoolFileMode is the mode of each payload file.
const hookSpoolFileMode os.FileMode = 0o600

// hookSpoolDirMode is the mode of ~/.sdf/spool.
const hookSpoolDirMode os.FileMode = 0o700

// hookSpoolDir is ~/.sdf/spool under the process home. An unknown home
// returns an error and the caller writes nothing.
func hookSpoolDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("home directory is unknown")
	}
	return filepath.Join(home, ".sdf", "spool"), nil
}

// hookSpoolCap reads SDF_HOOK_SPOOL_MAX_BYTES. A positive integer is the
// cap in bytes. Anything else, including an unset variable, keeps the
// default cap.
func hookSpoolCap() int64 {
	raw := strings.TrimSpace(os.Getenv("SDF_HOOK_SPOOL_MAX_BYTES"))
	if raw == "" {
		return hookSpoolMaxBytes
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return hookSpoolMaxBytes
	}
	return n
}

// hookSpoolEntry is one payload file. Send order is mtime, then name.
type hookSpoolEntry struct {
	path  string
	name  string
	size  int64
	mtime time.Time
}

// hookSpoolList reads the spool. A missing directory is an empty list.
// A file whose mtime is older than the TTL is removed here.
func hookSpoolList(dir string, now time.Time) ([]hookSpoolEntry, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cutoff := now.Add(-hookSpoolTTL)
	var live []hookSpoolEntry
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(dir, ent.Name())
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(path)
			continue
		}
		live = append(live, hookSpoolEntry{
			path:  path,
			name:  ent.Name(),
			size:  info.Size(),
			mtime: info.ModTime(),
		})
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].mtime.Equal(live[j].mtime) {
			return live[i].mtime.Before(live[j].mtime)
		}
		return live[i].name < live[j].name
	})
	return live, nil
}

// hookSpoolAppend stores body as one new file, then drops oldest files
// until the directory is within the cap. The new file is dropped last.
// A body larger than the cap is still written and then removed, so a
// full spool does not keep a payload that cannot fit.
func hookSpoolAppend(body []byte) error {
	dir, err := hookSpoolDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, hookSpoolDirMode); err != nil {
		return err
	}
	if err := os.Chmod(dir, hookSpoolDirMode); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "payload-")
	if err != nil {
		return err
	}
	name := f.Name()
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return err
	}
	if err := f.Chmod(hookSpoolFileMode); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return hookSpoolTrim(dir, hookSpoolCap(), time.Now())
}

// hookSpoolTrim removes the oldest files until the sum of sizes is at
// most cap. It lists first, so a file past the TTL is already gone.
func hookSpoolTrim(dir string, cap int64, now time.Time) error {
	live, err := hookSpoolList(dir, now)
	if err != nil {
		return err
	}
	var total int64
	for _, ent := range live {
		total += ent.size
	}
	for len(live) > 0 && total > cap {
		oldest := live[0]
		if err := os.Remove(oldest.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		total -= oldest.size
		live = live[1:]
	}
	return nil
}

// hookSpoolRead returns the bytes of one spooled file.
func hookSpoolRead(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// hookSpoolRemove deletes one spooled file after its post succeeded.
func hookSpoolRemove(path string) error {
	return os.Remove(path)
}
