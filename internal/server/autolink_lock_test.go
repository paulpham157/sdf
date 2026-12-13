package server

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

func TestGitStallDoesNotHoldTheWriteLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := decision.Add(db, decision.RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.",
		Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	restore := decision.TestingSetRunCommitExists(func(ctx context.Context, _, _ string) error {
		once.Do(func() { close(started) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	t.Cleanup(func() {
		restore()
		select {
		case <-release:
		default:
			close(release)
		}
	})
	srv := &Server{Store: db, Quiet: true}
	srv.writer = newCommitter(db, nil, nil)
	t.Cleanup(func() { srv.writer.Close() })

	errc := make(chan error, 1)
	go func() {
		errc <- srv.insertRecords([]record.Record{lockCommit("eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee")})
	}()
	select {
	case <-started:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("git did not start")
	}
	loaded := make(chan error, 1)
	go func() {
		_, err := db.LoadDecisions()
		loaded <- err
	}()
	select {
	case err := <-loaded:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("LoadDecisions blocked while git was stalled")
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("PRAGMA busy_timeout=500"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := raw.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("second connection could not take the write lock: %v", err)
	}
	_, _ = raw.Exec("ROLLBACK")
	close(release)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestStatementReplayDoesNotCallGitAgain(t *testing.T) {
	db := openCommitDB(t)
	if _, err := decision.Add(db, decision.RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.",
		Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	restore := decision.TestingSetRunCommitExists(func(context.Context, string, string) error {
		calls.Add(1)
		return nil
	})
	t.Cleanup(restore)
	var stmts atomic.Int32
	db.SetInsertStmtHook(func() error {
		if stmts.Add(1) == 1 {
			return errors.New("boom")
		}
		return nil
	})
	t.Cleanup(func() { db.SetInsertStmtHook(nil) })

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	c := newCommitter(db, func() {
		once.Do(func() { close(entered) })
		<-release
	}, nil)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		c.Close()
	})
	srv := &Server{Store: db, Quiet: true, writer: c}
	errc := make(chan error, 2)
	go func() {
		errc <- srv.insertRecords([]record.Record{lockCommit("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")})
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not take the first export")
	}
	go func() {
		errc <- srv.insertRecords([]record.Record{lockCommit("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")})
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c.mu.Lock()
		n := len(c.queue)
		c.mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second export was not queued")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-errc:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("commit did not finish")
		}
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("git calls %d, want 2 (one per commit, not again on replay)", got)
	}
}

func lockCommit(sha string) record.Record {
	return record.Record{
		Signal: "logs",
		Name:   record.Str("sdf.git.commit"),
		Attributes: map[string]any{
			"event.name":            "sdf.git.commit",
			"vcs.ref.head.revision": sha,
			"sdf.git.repo":          "/tmp/sdf-lock-checkout",
			"sdf.git.decision":      "use-sqlite",
		},
		Resource: map[string]any{"service.name": "grok"},
	}
}
