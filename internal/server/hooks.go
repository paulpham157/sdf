package server

import (
	"context"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/record"
)

// OnShutdown registers fn to run once, inside Shutdown, after HTTP
// handlers have been asked to finish and before the writer closes.
// A second registration replaces the first. otlpgrpc uses this to stop
// its listener without the HTTP package importing gRPC.
func (s *Server) OnShutdown(fn func()) {
	s.phaseMu.Lock()
	s.onShutdown = fn
	s.phaseMu.Unlock()
}

// BeforeInsert reports whether a new commit may start. A shutdown that
// has already started does not. The optional test hook can hold the
// request open. It must not be set in production.
func (s *Server) BeforeInsert() error {
	// A nil context means the server has not been started. Shutdown is
	// a cancelled context, not a nil one. The direct ingest tests and
	// the benchmark call in without Start.
	if s.ctx != nil && s.ctx.Err() != nil {
		return ErrStopping
	}
	if s.blockInsert != nil {
		if err := s.blockInsert(s.ctx); err != nil {
			return ErrStopping
		}
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		return ErrStopping
	}
	return nil
}

func (s *Server) beforeInsert() error { return s.BeforeInsert() }

// InsertRecords stores records and auto-links git commit events. HTTP
// and gRPC both use it, so a success is not acknowledged until those
// edges have been committed.
func (s *Server) InsertRecords(records []record.Record) error {
	return s.insertRecords(records)
}

// InsertRecordsAs is InsertRecords stamping actor on each stored row.
func (s *Server) InsertRecordsAs(records []record.Record, actor string) error {
	return s.insertRecordsAs(records, actor)
}

// BlockAfterInsert runs the test delay after a successful commit.
func (s *Server) BlockAfterInsert(ctx context.Context) {
	if s.blockAfterInsert != nil {
		s.blockAfterInsert(ctx)
	}
}

// Tokens is the per-token admission gate. Start installs it. A nil
// return means Start has not run.
func (s *Server) Tokens() *netlimit.Gate { return s.tokens }

// Budget is the in-flight byte budget. Start installs it.
func (s *Server) Budget() *netlimit.Budget { return s.budget }

// ResolvedLimits is the limit set Start resolved. Zero fields are the
// package defaults after Start.
func (s *Server) ResolvedLimits() netlimit.Limits { return s.lim }

// Authorized reports whether raw is a matching Bearer token. An empty
// server token accepts every value.
func (s *Server) Authorized(raw string) bool { return s.authorizedBearer(raw) }

// StartWriter launches the single OTLP committer. Start calls it. A
// benchmark that does not bind listeners calls it too.
func (s *Server) StartWriter() { s.startWriter() }

// CloseWriter stops the committer. A benchmark uses it in cleanup.
func (s *Server) CloseWriter() {
	if s.writer != nil {
		s.writer.Close()
	}
}
