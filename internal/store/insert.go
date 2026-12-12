package store

import "github.com/paulpham157/sdf/internal/record"

// InsertLinked appends records and then runs link inside the same
// BEGIN IMMEDIATE transaction as CommitPrepared. link may be nil. The
// callback sees the rows of this batch, including a row that ON CONFLICT
// skipped because its dedup_key was already stored. It must not call Store
// methods: those take the same mutex. It uses the Tx it is given. If link
// returns an error, or the commit fails, neither the rows nor anything
// link wrote are kept.
//
// The returned count is how many rows were newly inserted. A replay that
// conflicts on every dedup_key returns 0.
//
// The server's group-commit writer uses the same transaction: PrepareInsert
// plus WithLink, then CommitPrepared.
func (s *Store) InsertLinked(records []record.Record, link func(*Tx) error) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	prepared, err := s.PrepareInsert(records)
	if err != nil {
		return 0, err
	}
	if link != nil {
		prepared = prepared.WithLink(link)
	}
	return s.commitPrepared([]PreparedInsert{prepared})
}
