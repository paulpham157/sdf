package sessionread

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/record"

	_ "modernc.org/sqlite"
)

// Reasoning is one non-empty reasoning or thinking block. Order is the
// block's place among non-empty blocks in that session, starting at 0.
// Grok order follows cursorDiskKV rowid. Claude Code order follows the
// transcript.
type Reasoning struct {
	SessionID string
	Order     int
	Text      string
	EventID   string
}

// Skip is one session.sqlite the reader could not read. Path is the file.
type Skip struct {
	Path   string
	Reason string
}

type sqliteCursor struct {
	rowid    int64
	order    int
	size     int64
	mtime    int64
	walSize  int64
	walMtime int64
	hasWAL   bool
	change   uint32
}

const grokBlobPrefix = "agentKv:blob:"

// PollReasoning reads Grok session.sqlite files under home that have new
// cursorDiskKV rows since the last call, and returns Claude Code thinking
// blocks collected by the last Poll. SQLite is not opened when
// session.sqlite and its -wal sibling, if present, still match the last
// committed size and mtime and the file-header change counter is unchanged.
// A bad file is returned as a Skip once. Later polls retry it and do not
// report the same skip again.
func (t *Tail) PollReasoning(home string, stop <-chan struct{}) ([]Reasoning, []Skip, error) {
	if t.sqlite == nil {
		t.sqlite = map[string]sqliteCursor{}
	}
	if t.skipped == nil {
		t.skipped = map[string]struct{}{}
	}
	t.sqlitePending = map[string]sqliteCursor{}
	root := filepath.Join(home, ".grok", "agent-host", "sessions")
	blocks, skips, err := t.collectReasoning(root, stop, true)
	if len(t.pendingClaude) > 0 {
		blocks = append(append([]Reasoning{}, t.pendingClaude...), blocks...)
	}
	return blocks, skips, err
}

// CommitReasoning copies the sqlite cursors staged by the last
// PollReasoning onto the Tail and drops Claude thinking blocks that were
// stored. Call it only after those blocks were stored.
func (t *Tail) CommitReasoning() {
	if t == nil {
		return
	}
	t.pendingClaude = nil
	if t.sqlitePending == nil {
		return
	}
	if t.sqlite == nil {
		t.sqlite = map[string]sqliteCursor{}
	}
	for path, cur := range t.sqlitePending {
		t.sqlite[path] = cur
	}
	t.sqlitePending = nil
}

// ReadSessionDir reads one copied session folder. dir holds session.sqlite
// and, when present, meta.json. A missing sqlite file is an empty result.
func ReadSessionDir(dir string) ([]Reasoning, error) {
	path := filepath.Join(dir, "session.sqlite")
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	blocks, _, err := readSessionSQLite(dir, path, sqliteCursor{}, nil)
	return blocks, err
}

func (t *Tail) collectReasoning(root string, stop <-chan struct{}, reportSkip bool) ([]Reasoning, []Skip, error) {
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, nil
	}
	var out []Reasoning
	var skips []Skip
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if stopped(stop) {
			return errStop
		}
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || d.Name() != "session.sqlite" {
			return nil
		}
		dir := filepath.Dir(path)
		if t.sqliteHold != nil {
			if _, held := t.sqliteHold[path]; held {
				cur, bookErr := bookmarkSessionSQLite(path)
				if bookErr != nil {
					if _, seen := t.skipped[path]; !seen && reportSkip {
						t.skipped[path] = struct{}{}
						skips = append(skips, Skip{Path: path, Reason: bookErr.Error()})
					}
					return nil
				}
				delete(t.sqliteHold, path)
				delete(t.skipped, path)
				if t.sqlite == nil {
					t.sqlite = map[string]sqliteCursor{}
				}
				t.sqlite[path] = cur
			}
		}
		cur := t.sqlite[path]
		blocks, next, readErr := readSessionSQLite(dir, path, cur, stop)
		if readErr != nil {
			if _, seen := t.skipped[path]; !seen && reportSkip {
				t.skipped[path] = struct{}{}
				skips = append(skips, Skip{Path: path, Reason: readErr.Error()})
			}
			return nil
		}
		delete(t.skipped, path)
		if t.sqlitePending == nil {
			t.sqlitePending = map[string]sqliteCursor{}
		}
		t.sqlitePending[path] = next
		out = append(out, blocks...)
		return nil
	})
	if errors.Is(err, errStop) {
		return out, skips, nil
	}
	return out, skips, err
}

func readSessionSQLite(dir, path string, cur sqliteCursor, stop <-chan struct{}) ([]Reasoning, sqliteCursor, error) {
	if stopped(stop) {
		return nil, cur, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, cur, err
	}
	mtime := info.ModTime().UnixNano()
	walSize, walMtime, hasWAL, walErr := sessionWALStat(path)
	if walErr != nil {
		return nil, cur, walErr
	}
	if info.Size() < cur.size {
		cur = sqliteCursor{}
	}
	if sessionSQLiteUnchanged(info.Size(), mtime, walSize, walMtime, hasWAL, cur) {
		counter, counterErr := sqliteChangeCounter(path)
		if counterErr != nil {
			if errors.Is(counterErr, fs.ErrPermission) {
				return nil, cur, nil
			}
		} else if counter == cur.change {
			return nil, cur, nil
		}
	}
	db, err := openSessionRO(path)
	if err != nil {
		return nil, cur, err
	}
	defer db.Close()
	if err := requireCursorDiskKV(db); err != nil {
		return nil, cur, err
	}
	var maxRow sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(rowid) FROM cursorDiskKV`).Scan(&maxRow); err != nil {
		return nil, cur, err
	}
	if maxRow.Valid && maxRow.Int64 < cur.rowid {
		cur = sqliteCursor{}
	}
	sessionID := sessionIDOf(dir)
	rows, err := db.Query(`SELECT rowid, key, value FROM cursorDiskKV WHERE rowid > ? ORDER BY rowid`, cur.rowid)
	if err != nil {
		return nil, cur, err
	}
	defer rows.Close()
	order := cur.order
	last := cur.rowid
	var out []Reasoning
	for rows.Next() {
		if stopped(stop) {
			break
		}
		var rowid int64
		var key string
		var raw any
		if err := rows.Scan(&rowid, &key, &raw); err != nil {
			return nil, cur, err
		}
		last = rowid
		if !strings.HasPrefix(key, grokBlobPrefix) {
			continue
		}
		blocks := reasoningBlocks(blobBytes(raw))
		for i, text := range blocks {
			if strings.TrimSpace(text) == "" {
				continue
			}
			out = append(out, Reasoning{
				SessionID: sessionID,
				Order:     order,
				Text:      record.KeepReasoning(text),
				EventID:   reasoningEventID(sessionID, key, i),
			})
			order++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, cur, err
	}
	counter, err := sqliteChangeCounter(path)
	if err != nil {
		return nil, cur, err
	}
	next := sqliteCursor{
		rowid:    last,
		order:    order,
		size:     info.Size(),
		mtime:    mtime,
		walSize:  walSize,
		walMtime: walMtime,
		hasWAL:   hasWAL,
		change:   counter,
	}
	return out, next, nil
}

// sqliteChangeCounter reads the SQLite file-header change counter. A commit
// increments it even when the filesystem leaves size and mtime unchanged.
func sqliteChangeCounter(path string) (uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var hdr [28]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0, err
	}
	if string(hdr[:16]) != "SQLite format 3\x00" {
		return 0, errUnknownSessionSQLite
	}
	return binary.BigEndian.Uint32(hdr[24:28]), nil
}

// sessionWALStat reports the size and mtime of path+"-wal". A missing WAL
// is hasWAL false. Stat does not need read permission on the file.
func sessionWALStat(path string) (size, mtime int64, hasWAL bool, err error) {
	info, err := os.Stat(path + "-wal")
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, false, nil
		}
		return 0, 0, false, err
	}
	return info.Size(), info.ModTime().UnixNano(), true, nil
}

// sessionSQLiteUnchanged reports whether the main file and its WAL sibling
// still match the committed cursor. A zero cursor never matches, so the
// first poll of a path still opens SQLite.
func sessionSQLiteUnchanged(size, mtime, walSize, walMtime int64, hasWAL bool, cur sqliteCursor) bool {
	if cur.mtime == 0 {
		return false
	}
	if size != cur.size || mtime != cur.mtime {
		return false
	}
	if hasWAL != cur.hasWAL {
		return false
	}
	if !hasWAL {
		return true
	}
	return walSize == cur.walSize && walMtime == cur.walMtime
}

func openSessionRO(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	dsn := (&url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro&_pragma=busy_timeout(100)&_pragma=query_only(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func requireCursorDiskKV(db *sql.DB) error {
	var name string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'cursorDiskKV'`).Scan(&name)
	if err == sql.ErrNoRows {
		return errUnknownSessionSQLite
	}
	return err
}

var errUnknownSessionSQLite = errString("unknown session.sqlite shape")

type errString string

func (e errString) Error() string { return string(e) }

func sessionIDOf(dir string) string {
	body, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err == nil {
		var meta struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(body, &meta) == nil && meta.SessionID != "" {
			return meta.SessionID
		}
	}
	return filepath.Base(dir)
}

func reasoningBlocks(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var msg struct {
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return nil
	}
	if msg.Role != "" && msg.Role != "assistant" {
		return nil
	}
	var out []string
	for _, block := range msg.Content {
		if block.Type != "reasoning" {
			continue
		}
		out = append(out, block.Text)
	}
	return out
}

func reasoningEventID(session, key string, index int) string {
	sum := sha256.Sum256([]byte(session + "\x00" + key + "\x00" + strconv.Itoa(index)))
	return hex.EncodeToString(sum[:])
}

func blobBytes(v any) []byte {
	switch t := v.(type) {
	case []byte:
		return t
	case string:
		return []byte(t)
	default:
		return nil
	}
}
