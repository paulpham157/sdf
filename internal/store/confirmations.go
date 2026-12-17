package store

import (
	"context"
)

// confirmationsSchema is created by the first confirm, not by Open.
// A read of a file that has no decision_confirmations table is an empty
// confirmation list, and opening the file does not add the table.
// decision_id is UNIQUE: one id is confirmed at most once. A row is never
// updated or deleted. The decisions row is not changed.
const confirmationsSchema = `
CREATE TABLE IF NOT EXISTS decision_confirmations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    decision_id TEXT NOT NULL UNIQUE,
    recorded_at TEXT NOT NULL
);
`

// DecisionConfirmation is one append-only confirmation of a stored decision.
type DecisionConfirmation struct {
	DecisionID string
	RecordedAt string
}

// LoadDecisionConfirmationsContext returns every confirmation in insertion
// order. A file without the table returns an empty list.
func (s *Store) LoadDecisionConfirmationsContext(ctx context.Context) ([]DecisionConfirmation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return loadDecisionConfirmations(ctx, s.db)
}

// AppendDecisionConfirmation creates the table when it is missing, then
// appends c only if check, given every confirmation already stored, returns
// nil. The create, the read, the check, and the insert run in one BEGIN
// IMMEDIATE transaction. Nothing is updated or deleted.
func (s *Store) AppendDecisionConfirmation(c DecisionConfirmation, check func(existing []DecisionConfirmation) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	if _, err := conn.ExecContext(ctx, confirmationsSchema); err != nil {
		return err
	}
	existing, err := loadDecisionConfirmations(ctx, conn)
	if err != nil {
		return err
	}
	if err := check(existing); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO decision_confirmations (decision_id, recorded_at)
		VALUES (?, ?)
	`, c.DecisionID, c.RecordedAt); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	committed = true
	return nil
}

func hasConfirmationsTable(ctx context.Context, q rowQuerier) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'decision_confirmations'`).Scan(&n)
	return n > 0, err
}

func loadDecisionConfirmations(ctx context.Context, q rowQuerier) ([]DecisionConfirmation, error) {
	out := []DecisionConfirmation{}
	ok, err := hasConfirmationsTable(ctx, q)
	if err != nil || !ok {
		return out, err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT decision_id, recorded_at
		FROM decision_confirmations
		ORDER BY id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c DecisionConfirmation
		if err := rows.Scan(&c.DecisionID, &c.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
