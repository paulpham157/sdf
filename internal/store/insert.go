package store

import (
	"context"
	"time"

	"github.com/paulpham157/sdf/internal/record"
)

// InsertLinked appends records and then runs link inside the same
// BEGIN IMMEDIATE transaction. link may be nil. The callback sees the rows
// of this batch, including a row that ON CONFLICT skipped because its
// dedup_key was already stored. It must not call Store methods: those take
// the same mutex. It uses the Tx it is given. If link returns an error, or
// the commit fails, neither the rows nor anything link wrote are kept.
//
// The returned count is how many rows were newly inserted. A replay that
// conflicts on every dedup_key returns 0.
//
// A later group-commit writer can call execInsertOn and pass the same Tx
// to decision.AutoLinkGitCommitsTx; the SQL stays in this file.
func (s *Store) InsertLinked(records []record.Record, link func(*Tx) error) (int, error) {
	return s.insertBatch(records, link)
}

func (s *Store) insertBatch(records []record.Record, link func(*Tx) error) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	keep := s.keep
	s.mu.Unlock()
	records = record.RedactWith(records, keep)
	// JSON encoding does not touch the database. Doing it before the lock
	// keeps the writer mutex off the CPU path of a large export.
	rows, err := rowsForInsert(records)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()
	n, err := execInsertOn(ctx, conn, time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00"), rows)
	if err != nil {
		return 0, err
	}
	if link != nil {
		if err := link(&Tx{q: conn}); err != nil {
			return 0, err
		}
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return 0, err
	}
	committed = true
	return n, nil
}

func execInsertOn(ctx context.Context, q dbExec, received string, rows []insertRow) (int, error) {
	stmt, err := q.PrepareContext(ctx, insertRecordSQL)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	inserted := 0
	for _, row := range rows {
		res, err := stmt.ExecContext(ctx,
			received,
			row.signal,
			row.service,
			row.session,
			row.name,
			row.start,
			row.end,
			row.when,
			row.value,
			row.unit,
			row.temp,
			row.kind,
			row.attrs,
			row.res,
			row.body,
			row.trace,
			row.span,
			row.parent,
			row.statusCode,
			row.statusMessage,
			row.dedup,
			row.eventTime,
		)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n > 0 {
			inserted += int(n)
		}
	}
	// Same transaction as the rows, so a reader never sees the new records
	// under the old generation. A batch that inserted nothing leaves the
	// generation where it was.
	if inserted > 0 {
		if err := bumpRecordGeneration(ctx, q); err != nil {
			return 0, err
		}
	}
	return inserted, nil
}
