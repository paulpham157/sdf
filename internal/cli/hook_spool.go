package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// hookSpoolEnabled decides whether a retryable failure keeps the redacted
// payload on disk under ~/.sdf/spool. The owner has not yet decided
// whether redacted payloads may persist on disk, or whether that is on by
// default or opt-in. This is the one switch: set it to false and no emit
// writes a spool file. Files already spooled still drain. Tests swap it;
// no environment variable or flag reaches it.
var hookSpoolEnabled = true

// hookSpoolMaxBytes caps the whole spool. Over it, the oldest files go.
const hookSpoolMaxBytes int64 = 256 << 20

// hookSpoolTTL is how long a spooled file is kept. A file whose mtime is
// older than this is removed whenever sdf hook emit lists the spool,
// which every emit does.
const hookSpoolTTL = 7 * 24 * time.Hour

// hookSpoolReadLimit caps one spooled file. A larger file is not read, it
// is removed. It matches the stdin cap, so a payload that fits on the way
// in fits on the way out.
const hookSpoolReadLimit = hookEmitBodyLimit

// hookSpoolDrainFiles caps how many spooled files one emit posts. The
// rest wait for the next emit.
const hookSpoolDrainFiles = 16

// hookSpoolDrainShare is the part of hookEmitTimeout the drain may use.
// The new payload always has the rest.
const hookSpoolDrainShare = hookEmitTimeout / 2

// hookSpoolMinPost is the least drain time left for a spooled file's post
// to start. A post started with less would likely be cut off by the
// deadline, and a cut-off post that was fully written is treated as sent.
const hookSpoolMinPost = 250 * time.Millisecond

// hookSpoolClaimStale is how long a claimed file may sit before a later
// emit puts it back in the queue. A claim lives for one post, which is
// under hookEmitTimeout, so an older claim belongs to an emit that died.
const hookSpoolClaimStale = time.Minute

const (
	hookSpoolFileMode os.FileMode = 0o600
	hookSpoolDirMode  os.FileMode = 0o700

	hookSpoolPayloadPrefix = "payload-"
	hookSpoolTempPrefix    = "tmp-"
	hookSpoolClaimPrefix   = "claim-"
)

// hookSpoolRoot is ~/.sdf/spool. It returns false when the home directory
// is unknown or relative: a relative HOME would resolve against the
// working directory, which is the repo during a git hook.
func hookSpoolRoot() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return "", false
	}
	return filepath.Join(home, ".sdf", "spool"), true
}

// hookSpoolQueue is the directory for one kind and one validated URL. A
// file is only ever drained by an emit with the same kind and URL, so it
// reaches its own endpoint and port, with that emit's token.
func hookSpoolQueue(root, kind string, target *url.URL) string {
	sum := sha256.Sum256([]byte(kind + "\n" + target.String()))
	return filepath.Join(root, kind+"-"+hex.EncodeToString(sum[:8]))
}

// hookSpoolRealDir reports whether path is a directory and not a symlink.
func hookSpoolRealDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// hookSpoolEntry is one queued payload file.
type hookSpoolEntry struct {
	queue string
	name  string
	size  int64
}

func (e hookSpoolEntry) path() string { return filepath.Join(e.queue, e.name) }

// hookSpoolName is payload-<unix nanoseconds, 20 digits>-<random>. Names
// sort in write order, so send and eviction order do not depend on mtime.
func hookSpoolName(now time.Time) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%020d-%s", hookSpoolPayloadPrefix, now.UnixNano(), hex.EncodeToString(b[:])), nil
}

// hookSpoolList returns every regular payload-* file in every queue under
// root, oldest name first. It reads nothing else: a symlinked root or
// queue, a symlink, or any other name is skipped and left alone. A
// payload, temp, or claim file whose mtime is past the TTL is removed. A
// claim older than hookSpoolClaimStale goes back to the queue.
func hookSpoolList(root string, now time.Time) []hookSpoolEntry {
	if !hookSpoolRealDir(root) {
		return nil
	}
	queues, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	cutoff := now.Add(-hookSpoolTTL)
	var live []hookSpoolEntry
	for _, q := range queues {
		if !q.IsDir() {
			continue
		}
		queue := filepath.Join(root, q.Name())
		files, err := os.ReadDir(queue)
		if err != nil {
			continue
		}
		for _, f := range files {
			if !f.Type().IsRegular() {
				continue
			}
			name := f.Name()
			info, err := f.Info()
			if err != nil {
				continue
			}
			path := filepath.Join(queue, name)
			switch {
			case strings.HasPrefix(name, hookSpoolPayloadPrefix):
			case strings.HasPrefix(name, hookSpoolTempPrefix):
				if info.ModTime().Before(cutoff) {
					_ = os.Remove(path)
				}
				continue
			case strings.HasPrefix(name, hookSpoolClaimPrefix):
				payload, ok := hookSpoolRecoverClaim(queue, name, info, cutoff, now)
				if !ok {
					continue
				}
				name = payload
				path = filepath.Join(queue, name)
			default:
				continue
			}
			if info.ModTime().Before(cutoff) {
				_ = os.Remove(path)
				continue
			}
			live = append(live, hookSpoolEntry{queue: queue, name: name, size: info.Size()})
		}
	}
	sort.Slice(live, func(i, j int) bool {
		if live[i].name != live[j].name {
			return live[i].name < live[j].name
		}
		return live[i].queue < live[j].queue
	})
	return live
}

// hookSpoolClaimName is claim-<claim time in unix nanoseconds>-<payload name>.
func hookSpoolClaimName(name string, now time.Time) string {
	return fmt.Sprintf("%s%d-%s", hookSpoolClaimPrefix, now.UnixNano(), name)
}

// hookSpoolRecoverClaim puts back a claim whose emit died and returns its
// payload name, so this listing sends it. A claim past the TTL is
// removed. A fresh claim, or one it cannot parse, is left alone.
func hookSpoolRecoverClaim(queue, name string, info fs.FileInfo, cutoff, now time.Time) (string, bool) {
	path := filepath.Join(queue, name)
	if info.ModTime().Before(cutoff) {
		_ = os.Remove(path)
		return "", false
	}
	stamp, payload, ok := strings.Cut(strings.TrimPrefix(name, hookSpoolClaimPrefix), "-")
	if !ok || !strings.HasPrefix(payload, hookSpoolPayloadPrefix) {
		return "", false
	}
	nanos, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || now.Sub(time.Unix(0, nanos)) < hookSpoolClaimStale {
		return "", false
	}
	if os.Rename(path, filepath.Join(queue, payload)) != nil {
		return "", false
	}
	return payload, true
}

// hookSpoolAppend stores body as one new file in queue, then trims the
// spool to the cap. The bytes go to a temp file in the same directory,
// are synced, and are renamed into place, so a drain never sees a torn
// file. A symlinked root or queue is refused. A body over the read limit
// is not kept.
func hookSpoolAppend(root, queue string, body []byte, now time.Time) error {
	if !hookSpoolEnabled {
		return nil
	}
	if len(body) == 0 || len(body) > hookSpoolReadLimit {
		return errors.New("payload does not fit the spool")
	}
	return spoolWrite(root, queue, body, now)
}

// spoolWrite stores body in queue for hook payloads and forwarder batches.
func spoolWrite(root, queue string, body []byte, now time.Time) error {
	for i, dir := range []string{root, queue} {
		var err error
		if i == 0 {
			err = os.MkdirAll(dir, hookSpoolDirMode)
		} else {
			err = os.Mkdir(dir, hookSpoolDirMode)
		}
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		// Checked before the next directory is made inside it, so nothing
		// is created through a symlink.
		if !hookSpoolRealDir(dir) {
			return errors.New("spool directory is not a plain directory")
		}
		if err := os.Chmod(dir, hookSpoolDirMode); err != nil {
			return err
		}
	}
	name, err := hookSpoolName(now)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(queue, hookSpoolTempPrefix)
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = f.Chmod(hookSpoolFileMode)
	if err == nil {
		_, err = f.Write(body)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(queue, name))
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return hookSpoolTrim(root, hookSpoolMaxBytes, now)
}

// hookSpoolTrim removes the oldest files, by name, until the sum of sizes
// is at most limit. It lists first, so a file past the TTL is already gone.
func hookSpoolTrim(root string, limit int64, now time.Time) error {
	live := hookSpoolList(root, now)
	var total int64
	for _, ent := range live {
		total += ent.size
	}
	for len(live) > 0 && total > limit {
		if err := os.Remove(live[0].path()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		total -= live[0].size
		live = live[1:]
	}
	return nil
}

// hookSpoolDrain posts queued files for this queue only, oldest first,
// until ctx ends, less than hookSpoolMinPost is left, or
// hookSpoolDrainFiles were posted. Each file is first
// claimed by rename, so two emits never post the same file; a file
// another emit claimed is skipped. 2xx, or a fully written post with no
// answer, removes the file. A drop status,
// or a file that is not a readable regular file under the read limit, is
// removed and the drain goes on. A keep status puts the file back and
// stops the drain. A claim that cannot be made, or a file that cannot be
// removed after its post, stops the drain, so nothing is posted twice.
func hookSpoolDrain(ctx context.Context, root, queue string, send *hookSender) {
	if !hookSpoolRealDir(root) || !hookSpoolRealDir(queue) {
		return
	}
	posted := 0
	for _, ent := range hookSpoolList(root, time.Now()) {
		if ent.queue != queue {
			continue
		}
		if posted >= hookSpoolDrainFiles || ctx.Err() != nil {
			return
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < hookSpoolMinPost {
			return
		}
		claim := filepath.Join(queue, hookSpoolClaimName(ent.name, time.Now()))
		if err := os.Rename(ent.path(), claim); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return
		}
		body, ok := hookSpoolReadClaim(claim)
		if ok && send.prepare != nil {
			body, ok = send.prepare(body)
		}
		if !ok {
			if os.Remove(claim) != nil {
				return
			}
			continue
		}
		posted++
		if send.post(ctx, body) == hookEmitKeep {
			_ = os.Rename(claim, ent.path())
			return
		}
		if os.Remove(claim) != nil {
			return
		}
	}
}

// hookSpoolReadClaim reads one claimed file. It must be a regular file,
// not a symlink, the same file after open as before, non-empty, and at
// most hookSpoolReadLimit bytes.
func hookSpoolReadClaim(path string) ([]byte, bool) {
	return spoolRead(path, hookSpoolReadLimit)
}

func spoolRead(path string, limit int64) ([]byte, bool) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > limit {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(body) == 0 || int64(len(body)) > limit {
		return nil, false
	}
	return body, true
}

func forwardSpoolRemove(path string) error { return os.Remove(path) }
