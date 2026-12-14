package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// hookSpoolCap is the production spool budget, about 256 MiB.
const hookSpoolCap = 256 << 20

// hookSpoolTTL is how long a spooled payload is kept.
const hookSpoolTTL = 7 * 24 * time.Hour

// hookSpoolCapEnv is the test cap. Unset or empty keeps hookSpoolCap.
// It is not user-facing configuration. The sealed tests set the same
// name from their own constant.
const hookSpoolCapEnv = "SDF_HOOK_SPOOL_MAX_BYTES"

// hookSpoolDir is ~/.sdf/spool under the process home.
func hookSpoolDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", err
	}
	return filepath.Join(home, ".sdf", "spool"), nil
}

// hookSpoolCapBytes is the test cap when SDF_HOOK_SPOOL_MAX_BYTES is a
// positive integer, otherwise the production cap.
func hookSpoolCapBytes() int64 {
	raw := strings.TrimSpace(os.Getenv(hookSpoolCapEnv))
	if raw == "" {
		return hookSpoolCap
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return hookSpoolCap
	}
	return n
}

type spoolFile struct {
	path string
	size int64
	mod  time.Time
}

// spoolHookPayload writes body under ~/.sdf/spool. The directory is 0700
// and the file is 0600. Files older than 7 days are removed. When the
// directory would pass the cap, the oldest files go first. body is already
// redacted. The spool is not a file sdf rollback restores, so the writes
// stay in this file and do not go through internal/backup.
func spoolHookPayload(body []byte) error {
	dir, err := hookSpoolDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	now := time.Now()
	files, err := readSpool(dir, now)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%d-%d.json", now.UnixNano(), os.Getpid())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	files = append(files, spoolFile{path: path, size: int64(len(body)), mod: now})
	return trimSpool(files, hookSpoolCapBytes())
}

// readSpool lists payload files and drops those older than the TTL.
func readSpool(dir string, now time.Time) ([]spoolFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []spoolFile
	cutoff := now.Add(-hookSpoolTTL)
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
		files = append(files, spoolFile{path: path, size: info.Size(), mod: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.Before(files[j].mod)
		}
		return files[i].path < files[j].path
	})
	return files, nil
}

// trimSpool removes the oldest files until the directory fits in cap.
// The newest file stays even when it alone is larger than the cap, so a
// single payload is not deleted the moment it is written.
func trimSpool(files []spoolFile, cap int64) error {
	total := int64(0)
	for _, f := range files {
		total += f.size
	}
	for len(files) > 1 && total > cap {
		oldest := files[0]
		if err := os.Remove(oldest.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		total -= oldest.size
		files = files[1:]
	}
	return nil
}
