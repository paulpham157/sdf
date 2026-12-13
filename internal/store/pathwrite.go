package store

import (
	"database/sql"
	"sort"
	"time"
)

// PathWrite is one local tool write. Written is nil when the transcript
// record had no timestamp. The row holds no prompt, stdout, diff, or command.
type PathWrite struct {
	Agent     string
	SessionID string
	Repo      string
	Branch    string
	Path      string
	Written   *time.Time
}

// PathWriteWarning is one repo and path written by two or more sessions
// inside the overlap window.
type PathWriteWarning struct {
	Repo       string
	Path       string
	SessionIDs []string
}

// PutPathWrite inserts row. A second insert of the same agent, session,
// repo, path, and time is a no-op.
func (s *Store) PutPathWrite(row PathWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	nano := int64(0)
	if row.Written != nil {
		nano = row.Written.UnixNano()
	}
	_, err := s.db.Exec(`
INSERT INTO path_writes (agent, session_id, repo, branch, path, written_unix_nano)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(agent, session_id, repo, path, written_unix_nano) DO NOTHING`,
		row.Agent, row.SessionID, row.Repo, row.Branch, row.Path, nano)
	return err
}

// PathWrites lists stored writes in insertion order.
func (s *Store) PathWrites() ([]PathWrite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT agent, session_id, repo, branch, path, written_unix_nano FROM path_writes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PathWrite
	for rows.Next() {
		var row PathWrite
		var nano int64
		if err := rows.Scan(&row.Agent, &row.SessionID, &row.Repo, &row.Branch, &row.Path, &nano); err != nil {
			return nil, err
		}
		if nano != 0 {
			t := time.Unix(0, nano).UTC()
			row.Written = &t
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// PathWriteWarnings returns one warning per repo and path when two different
// session ids wrote that path at timestamps at most window apart. A write
// with no timestamp does not pair. Session ids are sorted.
func (s *Store) PathWriteWarnings(window time.Duration) ([]PathWriteWarning, error) {
	rows, err := s.PathWrites()
	if err != nil {
		return nil, err
	}
	type key struct{ repo, path string }
	groups := map[key][]PathWrite{}
	var order []key
	for _, row := range rows {
		k := key{row.Repo, row.Path}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], row)
	}
	var warns []PathWriteWarning
	for _, k := range order {
		ids := overlappingSessions(groups[k], window)
		if len(ids) < 2 {
			continue
		}
		warns = append(warns, PathWriteWarning{Repo: k.repo, Path: k.path, SessionIDs: ids})
	}
	return warns, nil
}

func overlappingSessions(rows []PathWrite, window time.Duration) []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for i := 0; i < len(rows); i++ {
		if rows[i].Written == nil {
			continue
		}
		for j := i + 1; j < len(rows); j++ {
			if rows[j].Written == nil || rows[i].SessionID == rows[j].SessionID {
				continue
			}
			d := rows[i].Written.Sub(*rows[j].Written)
			if d < 0 {
				d = -d
			}
			if d <= window {
				add(rows[i].SessionID)
				add(rows[j].SessionID)
			}
		}
	}
	sort.Strings(ids)
	return ids
}

// DeletePathWrites removes every path write. A missing table is left alone
// so a read-only dry run of an older file does not fail.
func (s *Store) DeletePathWrites() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return deletePathWrites(s.db)
}

func deletePathWrites(q interface {
	Exec(string, ...any) (sql.Result, error)
	QueryRow(string, ...any) *sql.Row
}) error {
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'path_writes'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	_, err := q.Exec(`DELETE FROM path_writes`)
	return err
}
