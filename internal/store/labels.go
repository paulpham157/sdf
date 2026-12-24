package store

import (
	"context"
	"database/sql"
)

// labelsSchema is the one table session labels add. It is created by
// migrateLabels, not by the base schema, so the change is additive: no
// existing table or column changes, and a binary that predates it reads
// the file exactly as before and never sees the table.
//
// session_id is the primary key: one session holds one label set. A later
// sdf label for the same session replaces that row. The table stores only
// the short label values. It does not store prompt or tool text.
const labelsSchema = `
CREATE TABLE IF NOT EXISTS session_labels (
    session_id TEXT PRIMARY KEY,
    variant TEXT,
    harness TEXT,
    parent_run TEXT,
    phase TEXT,
    trial INTEGER,
    task TEXT,
    stop_reason TEXT,
    gate TEXT
);
`

// SessionLabel is the analysis tags stored for one session. Empty strings
// and a nil Trial mean that flag was not set.
type SessionLabel struct {
	SessionID  string
	Variant    string
	Harness    string
	ParentRun  string
	Phase      string
	Trial      *int
	Task       string
	StopReason string
	Gate       string
}

// migrateLabels creates session_labels if it is missing. It is idempotent.
// On a file this process cannot write, the table cannot be created; that
// is not an error, since reads treat a missing table as no labels, and the
// store stays readable as before.
func (s *Store) migrateLabels() error {
	if _, err := s.db.Exec(labelsSchema); err != nil {
		if sqliteCode(err)&0xff == sqliteReadonly {
			return nil
		}
		return err
	}
	return nil
}

// PutSessionLabel stores one label set for SessionID, replacing any set
// already stored for that session. The caller has checked that the session
// exists and that each text value is within the cap.
func (s *Store) PutSessionLabel(label SessionLabel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(labelsSchema); err != nil {
		return err
	}
	var trial any
	if label.Trial != nil {
		trial = *label.Trial
	}
	_, err := s.db.Exec(`
		INSERT INTO session_labels (
			session_id, variant, harness, parent_run, phase, trial, task, stop_reason, gate
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			variant = excluded.variant,
			harness = excluded.harness,
			parent_run = excluded.parent_run,
			phase = excluded.phase,
			trial = excluded.trial,
			task = excluded.task,
			stop_reason = excluded.stop_reason,
			gate = excluded.gate
	`, label.SessionID, nullIfEmpty(label.Variant), nullIfEmpty(label.Harness),
		nullIfEmpty(label.ParentRun), nullIfEmpty(label.Phase), trial,
		nullIfEmpty(label.Task), nullIfEmpty(label.StopReason), nullIfEmpty(label.Gate))
	return err
}

// LoadSessionLabels returns every stored label set, ordered by session id.
// A file without the table returns an empty list.
func (s *Store) LoadSessionLabels() ([]SessionLabel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return loadSessionLabels(context.Background(), s.db)
}

func loadSessionLabels(ctx context.Context, q rowQuerier) ([]SessionLabel, error) {
	out := []SessionLabel{}
	ok, err := hasLabelsTable(ctx, q)
	if err != nil || !ok {
		return out, err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT session_id, variant, harness, parent_run, phase, trial, task, stop_reason, gate
		FROM session_labels
		ORDER BY session_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			row                             SessionLabel
			variant, harness, parent, phase sql.NullString
			task, stop, gate                sql.NullString
			trial                           sql.NullInt64
		)
		if err := rows.Scan(&row.SessionID, &variant, &harness, &parent, &phase, &trial, &task, &stop, &gate); err != nil {
			return nil, err
		}
		row.Variant = variant.String
		row.Harness = harness.String
		row.ParentRun = parent.String
		row.Phase = phase.String
		row.Task = task.String
		row.StopReason = stop.String
		row.Gate = gate.String
		if trial.Valid {
			n := int(trial.Int64)
			row.Trial = &n
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func hasLabelsTable(ctx context.Context, q rowQuerier) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'session_labels'`).Scan(&n)
	return n > 0, err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
