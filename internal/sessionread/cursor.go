package sessionread

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Cursor is one persisted session-reader position. Offset is the next
// unread byte of a .jsonl file. Rowid is the last cursorDiskKV rowid
// read from a session.sqlite file.
type Cursor struct {
	Path          string
	Size          int64
	Mtime         int64
	Offset        int64
	Rowid         int64
	Order         int
	WALSize       int64
	WALMtime      int64
	HasWAL        bool
	ChangeCounter uint32
}

// Restore loads saved cursors onto the Tail. A later Poll then resumes
// from those positions.
func (t *Tail) Restore(cursors []Cursor) {
	if t.files == nil {
		t.files = map[string]fileCursor{}
	}
	if t.sqlite == nil {
		t.sqlite = map[string]sqliteCursor{}
	}
	for _, c := range cursors {
		if strings.HasSuffix(c.Path, ".jsonl") {
			t.files[c.Path] = fileCursor{offset: c.Offset, order: c.Order, size: c.Size, mtime: c.Mtime}
			continue
		}
		t.sqlite[c.Path] = sqliteCursor{
			rowid:    c.Rowid,
			order:    c.Order,
			size:     c.Size,
			mtime:    c.Mtime,
			walSize:  c.WALSize,
			walMtime: c.WALMtime,
			hasWAL:   c.HasWAL,
			change:   c.ChangeCounter,
		}
	}
}

// Snapshot returns the Tail's current cursors, filling size and mtime
// from the files on disk when those stats are still readable.
func (t *Tail) Snapshot() []Cursor {
	var out []Cursor
	for path, cur := range t.files {
		row := Cursor{Path: path, Offset: cur.offset, Order: cur.order, Size: cur.size, Mtime: cur.mtime}
		if info, err := os.Stat(path); err == nil {
			row.Size = info.Size()
			row.Mtime = info.ModTime().UnixNano()
		}
		out = append(out, row)
	}
	for path, cur := range t.sqlite {
		out = append(out, Cursor{
			Path:          path,
			Size:          cur.size,
			Mtime:         cur.mtime,
			Rowid:         cur.rowid,
			Order:         cur.order,
			WALSize:       cur.walSize,
			WALMtime:      cur.walMtime,
			HasWAL:        cur.hasWAL,
			ChangeCounter: cur.change,
		})
	}
	return out
}

// BookmarkUnseen records the current end of every session file that has
// no cursor yet. A Grok .jsonl file is bookmarked at its size. A Claude
// Code .jsonl bookmark stops after the last complete line, so a line that
// is still being written stays unread, and records the count of non-empty
// historical thinking blocks as order, so a later live block keeps its
// place in the session. A Claude transcript that cannot be read is left
// unread and held for a later poll. Grok transcripts and session.sqlite
// files are still bookmarked, so the first poll does not store their
// history. A session.sqlite file is bookmarked at MAX(rowid) of
// cursorDiskKV, with order set to the count of non-empty historical
// reasoning blocks. A session.sqlite that cannot be read is left unread
// and BookmarkUnseen returns that error so a later call can retry.
// Existing cursors stay.
func (t *Tail) BookmarkUnseen(home string, stop <-chan struct{}) error {
	if t.files == nil {
		t.files = map[string]fileCursor{}
	}
	if t.sqlite == nil {
		t.sqlite = map[string]sqliteCursor{}
	}
	if t.sqliteHold == nil {
		t.sqliteHold = map[string]struct{}{}
	}
	if t.jsonlHold == nil {
		t.jsonlHold = map[string]struct{}{}
	}
	var firstErr error
	note := func(err error) error {
		if err == nil {
			return nil
		}
		if errors.Is(err, errStop) {
			return err
		}
		if firstErr == nil {
			firstErr = err
		}
		return nil
	}
	if err := note(t.bookmarkJSONL(filepath.Join(home, ".claude", "projects"), true, stop)); err != nil {
		return err
	}
	if err := note(t.bookmarkJSONL(filepath.Join(home, ".grok", "agent-host", "projects"), false, stop)); err != nil {
		return err
	}
	if err := note(t.bookmarkSQLite(filepath.Join(home, ".grok", "agent-host", "sessions"), stop)); err != nil {
		return err
	}
	return firstErr
}

func (t *Tail) bookmarkJSONL(root string, claude bool, stop <-chan struct{}) error {
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return nil
	}
	var firstErr error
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
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if !claude && !underAgentTranscripts(path) {
			return nil
		}
		if _, ok := t.files[path]; ok {
			return nil
		}
		if claude {
			cur, bookErr := bookmarkClaudeJSONL(path, stop)
			if bookErr != nil {
				if os.IsNotExist(bookErr) {
					return nil
				}
				if t.jsonlHold == nil {
					t.jsonlHold = map[string]struct{}{}
				}
				t.jsonlHold[path] = struct{}{}
				if firstErr == nil {
					firstErr = bookErr
				}
				return nil
			}
			delete(t.jsonlHold, path)
			t.files[path] = cur
			return nil
		}
		st, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		t.files[path] = fileCursor{offset: st.Size(), size: st.Size(), mtime: st.ModTime().UnixNano()}
		return nil
	})
	if err != nil {
		return err
	}
	return firstErr
}

// bookmarkClaudeJSONL bookmarks one Claude transcript at the end of its
// last complete line and records the non-empty thinking count as order.
// A file that cannot be read is not bookmarked.
func bookmarkClaudeJSONL(path string, stop <-chan struct{}) (fileCursor, error) {
	st, err := os.Stat(path)
	if err != nil {
		return fileCursor{}, err
	}
	order, offset, err := countClaudeThinking(path, stop)
	if err != nil {
		return fileCursor{}, err
	}
	return fileCursor{offset: offset, order: order, size: st.Size(), mtime: st.ModTime().UnixNano()}, nil
}

func (t *Tail) bookmarkSQLite(root string, stop <-chan struct{}) error {
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return nil
	}
	var firstErr error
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
		if _, ok := t.sqlite[path]; ok {
			return nil
		}
		cur, bookErr := bookmarkSessionSQLite(path)
		if bookErr != nil {
			if t.sqliteHold == nil {
				t.sqliteHold = map[string]struct{}{}
			}
			t.sqliteHold[path] = struct{}{}
			if firstErr == nil {
				firstErr = bookErr
			}
			return nil
		}
		delete(t.sqliteHold, path)
		t.sqlite[path] = cur
		return nil
	})
	if err != nil {
		return err
	}
	return firstErr
}

func bookmarkSessionSQLite(path string) (sqliteCursor, error) {
	info, err := os.Stat(path)
	if err != nil {
		return sqliteCursor{}, err
	}
	mtime := info.ModTime().UnixNano()
	walSize, walMtime, hasWAL, walErr := sessionWALStat(path)
	if walErr != nil {
		return sqliteCursor{}, walErr
	}
	db, err := openSessionRO(path)
	if err != nil {
		return sqliteCursor{}, err
	}
	defer db.Close()
	if err := requireCursorDiskKV(db); err != nil {
		return sqliteCursor{}, err
	}
	var max sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(rowid) FROM cursorDiskKV`).Scan(&max); err != nil {
		return sqliteCursor{}, err
	}
	var last int64
	if max.Valid {
		last = max.Int64
	}
	order, err := countSessionReasoning(db, last)
	if err != nil {
		return sqliteCursor{}, err
	}
	counter, err := sqliteChangeCounter(path)
	if err != nil {
		return sqliteCursor{}, err
	}
	return sqliteCursor{
		rowid:    last,
		order:    order,
		size:     info.Size(),
		mtime:    mtime,
		walSize:  walSize,
		walMtime: walMtime,
		hasWAL:   hasWAL,
		change:   counter,
	}, nil
}

// countSessionReasoning is the number of non-empty reasoning blocks in
// cursorDiskKV rows up to last. Bookmark stores that count as order and
// does not emit the historical blocks.
func countSessionReasoning(db *sql.DB, last int64) (int, error) {
	rows, err := db.Query(`SELECT key, value FROM cursorDiskKV WHERE rowid <= ? ORDER BY rowid`, last)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	order := 0
	for rows.Next() {
		var key string
		var raw any
		if err := rows.Scan(&key, &raw); err != nil {
			return 0, err
		}
		if !strings.HasPrefix(key, grokBlobPrefix) {
			continue
		}
		for _, text := range reasoningBlocks(blobBytes(raw)) {
			if strings.TrimSpace(text) == "" {
				continue
			}
			order++
		}
	}
	return order, rows.Err()
}
