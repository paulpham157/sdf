package store

// sessionCursorSchema stores one session-reader cursor per file. It is
// created by migrateSessionCursors, not by the base schema, so the change
// is additive: no existing table or column changes.
//
// path is the transcript or session.sqlite path. size and mtime are the
// file stats at the last successful read. offset is the next unread byte
// of a .jsonl file. rowid is the last cursorDiskKV rowid read from a
// session.sqlite file. "order" is the next reasoning-block index.
// wal_size, wal_mtime, has_wal, and change_counter are the WAL stats that
// let a later poll skip opening SQLite when nothing changed.
const sessionCursorSchema = `
CREATE TABLE IF NOT EXISTS session_cursors (
    path TEXT PRIMARY KEY,
    size INTEGER NOT NULL,
    mtime INTEGER NOT NULL,
    offset INTEGER NOT NULL,
    rowid INTEGER NOT NULL,
    "order" INTEGER NOT NULL,
    wal_size INTEGER NOT NULL,
    wal_mtime INTEGER NOT NULL,
    has_wal INTEGER NOT NULL,
    change_counter INTEGER NOT NULL
);
`

// SessionCursor is one persisted session-reader position.
type SessionCursor struct {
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

// migrateSessionCursors creates session_cursors if it is missing. It is
// idempotent. On a file this process cannot write, the table cannot be
// created; that is not an error for a reader.
func (s *Store) migrateSessionCursors() error {
	if _, err := s.db.Exec(sessionCursorSchema); err != nil {
		if sqliteCode(err)&0xff == sqliteReadonly {
			return nil
		}
		return err
	}
	return nil
}

// LoadSessionCursors returns every stored session-reader cursor.
// A file without the table returns an empty list.
func (s *Store) LoadSessionCursors() ([]SessionCursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'session_cursors'`).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return []SessionCursor{}, nil
	}
	rows, err := s.db.Query(`
		SELECT path, size, mtime, offset, rowid, "order", wal_size, wal_mtime, has_wal, change_counter
		FROM session_cursors
		ORDER BY path
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionCursor{}
	for rows.Next() {
		var (
			row    SessionCursor
			hasWAL int
			change int64
		)
		if err := rows.Scan(&row.Path, &row.Size, &row.Mtime, &row.Offset, &row.Rowid, &row.Order, &row.WALSize, &row.WALMtime, &hasWAL, &change); err != nil {
			return nil, err
		}
		row.HasWAL = hasWAL != 0
		row.ChangeCounter = uint32(change)
		out = append(out, row)
	}
	return out, rows.Err()
}

// PutSessionCursors upserts each cursor. A later write for the same path
// replaces the previous row.
func (s *Store) PutSessionCursors(cursors []SessionCursor) error {
	if len(cursors) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(sessionCursorSchema); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`
		INSERT INTO session_cursors (
			path, size, mtime, offset, rowid, "order", wal_size, wal_mtime, has_wal, change_counter
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			size = excluded.size,
			mtime = excluded.mtime,
			offset = excluded.offset,
			rowid = excluded.rowid,
			"order" = excluded."order",
			wal_size = excluded.wal_size,
			wal_mtime = excluded.wal_mtime,
			has_wal = excluded.has_wal,
			change_counter = excluded.change_counter
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range cursors {
		hasWAL := 0
		if row.HasWAL {
			hasWAL = 1
		}
		if _, err := stmt.Exec(row.Path, row.Size, row.Mtime, row.Offset, row.Rowid, row.Order, row.WALSize, row.WALMtime, hasWAL, int64(row.ChangeCounter)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
