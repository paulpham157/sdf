package server

import (
	"io"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

// insertRecords stores records and, for each sdf.git.commit event, appends
// any auto-link implements edges before returning. The HTTP and gRPC
// ingest paths both use this, so a 200 or a successful Export is not
// acknowledged until those edges have been committed. Decision ids on the
// hook event are read for linking and are not stored on the row.
//
// JSON is marshaled before the queue. A value encoding/json rejects, such
// as a NaN attribute, fails this export alone and is not batched with
// exports that would commit. The grouped writer inserts the rows and runs
// the auto-link in that same transaction, so a failed link or a failed
// commit keeps neither.
func (s *Server) insertRecords(records []record.Record) error {
	stored := decision.WithoutGitDecisionAttributes(records)
	prepared, err := s.Store.PrepareInsert(stored)
	if err != nil {
		return err
	}
	log := s.log
	if log == nil {
		log = io.Discard
	}
	prepared = prepared.WithLink(func(tx *store.Tx) error {
		return decision.AutoLinkGitCommitsTx(tx, records, log)
	})
	return s.submit(prepared)
}
