package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hookSpoolPathMarker separates the payload from the path it was saved
// for. The marker is part of the file name, never part of the payload
// bytes, so a sealed check of those bytes still sees only the body that
// would have been posted.
const hookSpoolPathMarker = ".path-"

// hookSpoolSeq is the order of files written in one process. It is
// seeded from the clock so a later process still sorts after an earlier
// one when both files share an mtime.
var hookSpoolSeq struct {
	mu   sync.Mutex
	n    uint64
	seed bool
}

func nextHookSpoolSeq() uint64 {
	hookSpoolSeq.mu.Lock()
	defer hookSpoolSeq.mu.Unlock()
	if !hookSpoolSeq.seed {
		hookSpoolSeq.n = uint64(time.Now().UnixNano())
		hookSpoolSeq.seed = true
	}
	hookSpoolSeq.n++
	return hookSpoolSeq.n
}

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
// requestPath is the URL path the payload was saved for. It comes from
// the file name, not from the file bytes.
type hookSpoolEntry struct {
	path        string
	name        string
	size        int64
	mtime       time.Time
	seq         uint64
	requestPath string
}

// hookSpoolPathLabel turns a URL path into the suffix of a spool file
// name. An empty path is recorded as "/".
func hookSpoolPathLabel(requestPath string) string {
	if requestPath == "" {
		requestPath = "/"
	}
	label := strings.TrimPrefix(requestPath, "/")
	label = strings.ReplaceAll(label, "/", "_")
	if label == "" {
		return "_"
	}
	return label
}

// hookSpoolNameParts reads the order and the path a spool file was saved
// for. A name without the marker has no path and does not match a later
// emit. The order is zero when the name has none.
func hookSpoolNameParts(name string) (seq uint64, requestPath string) {
	base, label, ok := strings.Cut(name, hookSpoolPathMarker)
	if !ok || label == "" {
		return 0, ""
	}
	if order, _, found := strings.Cut(base, "-"); found {
		if n, err := strconv.ParseUint(order, 10, 64); err == nil {
			seq = n
		}
	}
	if label == "_" {
		return seq, "/"
	}
	return seq, "/" + strings.ReplaceAll(label, "_", "/")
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
		seq, requestPath := hookSpoolNameParts(ent.Name())
		live = append(live, hookSpoolEntry{
			path:        path,
			name:        ent.Name(),
			size:        info.Size(),
			mtime:       info.ModTime(),
			seq:         seq,
			requestPath: requestPath,
		})
	}
	sort.Slice(live, func(i, j int) bool {
		if live[i].seq != live[j].seq && live[i].seq != 0 && live[j].seq != 0 {
			return live[i].seq < live[j].seq
		}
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
// full spool does not keep a payload that cannot fit. requestPath is
// the URL path this payload was saved for. It is written into the file
// name, not into the payload bytes.
func hookSpoolAppend(body []byte, requestPath string) error {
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
	tmp := f.Name()
	// Order is a zero-padded prefix so two files from different processes,
	// written within one mtime tick, still sort oldest first by name.
	// The path stays a suffix. CreateTemp would put its random part last,
	// so the file is renamed after it is written.
	seq := fmt.Sprintf("%020d", nextHookSpoolSeq())
	name := filepath.Join(dir, seq+"-"+filepath.Base(tmp)+hookSpoolPathMarker+hookSpoolPathLabel(requestPath))
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(hookSpoolFileMode); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	info, err := os.Stat(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// CreateTemp puts its random suffix at the end of the name. Rename
	// so the saved path stays a suffix the next emit can read. Rename
	// updates mtime, which would make this file look newest and then
	// oldest of a burst written in the same second, so the write time
	// is put back.
	if err := os.Rename(tmp, name); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	written := info.ModTime()
	if err := os.Chtimes(name, written, written); err != nil {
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
