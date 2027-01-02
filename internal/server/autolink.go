package server

import (
	"io"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
)

// insertRecords stores records and, for each sdf.git.commit event, appends
// any auto-link implements edges before returning. The HTTP and gRPC
// ingest paths both use this, so a 200 or a successful Export is not
// acknowledged until those edges have been committed. Decision ids on the
// hook event are read for linking and are not stored on the row.
//
// JSON is marshaled before the queue. A value encoding/json rejects, such
// as a NaN attribute, fails this export alone and is not batched with
// exports that would commit. Git existence checks run before the write
// transaction, once for the exports gathered into that commit. The
// transaction inserts the rows and applies those results with SQL only, so
// a failed link or a failed commit keeps neither, and a replay does not
// call git again.
func (s *Server) insertRecords(records []record.Record) error {
	return s.insertRecordsAs(records, "")
}

func (s *Server) insertRecordsAs(records []record.Record, actor string) error {
	stored := decision.WithoutGitDecisionAttributes(records)
	prepared, err := s.Store.PrepareInsert(stored)
	if err != nil {
		return err
	}
	log := s.log
	if log == nil {
		log = io.Discard
	}
	// Git runs in submitLinked, before BEGIN IMMEDIATE. The transaction
	// applies the plan with SQL only, and a statement-error replay uses
	// that same plan.
	return s.submitLinked(prepared.WithActor(actor), records, log)
}
