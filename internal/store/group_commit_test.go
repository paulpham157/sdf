package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/record"
)

func TestPrepareInsertRejectsNaNBeforeAnyWrite(t *testing.T) {
	db := openGroupDB(t)
	_, err := db.PrepareInsert([]record.Record{{
		Signal:     "logs",
		Attributes: map[string]any{"n": math.NaN()},
		Resource:   map[string]any{},
	}})
	if err == nil {
		t.Fatal("NaN attribute was prepared")
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestCommitPreparedOrdersBatchesAndSharesReceivedAt(t *testing.T) {
	db := openGroupDB(t)
	var batches []PreparedInsert
	for _, name := range []string{"a", "b", "c"} {
		p, err := db.PrepareInsert([]record.Record{
			{Signal: "logs", Name: record.Str(name), Attributes: map[string]any{"i": "1"}, Resource: map[string]any{}},
			{Signal: "logs", Name: record.Str(name), Attributes: map[string]any{"i": "2"}, Resource: map[string]any{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		batches = append(batches, p)
	}
	if err := db.CommitPrepared(batches); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 {
		t.Fatalf("%d rows", len(rows))
	}
	want := []string{"a", "a", "b", "b", "c", "c"}
	var prev int64
	for i, rec := range rows {
		if rec.Name == nil || *rec.Name != want[i] {
			t.Fatalf("row %d name %v", i, rec.Name)
		}
		if rec.ID != prev+1 && prev != 0 {
			t.Fatalf("id %d after %d", rec.ID, prev)
		}
		prev = rec.ID
	}
}

func TestCommitPreparedBeginImmediateHoldsTheWriteLock(t *testing.T) {
	db := openGroupDB(t)
	started := make(chan struct{})
	release := make(chan struct{})
	db.SetInsertStmtHook(func() error {
		close(started)
		<-release
		return nil
	})
	p, err := db.PrepareInsert([]record.Record{{
		Signal: "logs", Name: record.Str("held"), Attributes: map[string]any{}, Resource: map[string]any{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		errc <- db.CommitPrepared([]PreparedInsert{p})
	}()
	select {
	case <-started:
	case err := <-errc:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("commit did not reach the insert")
	}
	other, err := sql.Open("sqlite", db.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := other.ExecContext(ctx, `BEGIN IMMEDIATE`); err == nil {
		t.Fatal("BEGIN IMMEDIATE succeeded while CommitPrepared was in its transaction")
	}
	close(release)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestCommitPreparedLockTimeoutIsGlobal(t *testing.T) {
	db := openGroupDB(t)
	hold, err := sql.Open("sqlite", db.Path())
	if err != nil {
		t.Fatal(err)
	}
	hold.SetMaxOpenConns(1)
	conn, err := hold.Conn(context.Background())
	if err != nil {
		hold.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		conn.Close()
		hold.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		conn.Close()
		hold.Close()
	})
	p, err := db.PrepareInsert([]record.Record{{
		Signal: "logs", Name: record.Str("locked"), Attributes: map[string]any{}, Resource: map[string]any{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = db.CommitPrepared([]PreparedInsert{p})
	if time.Since(start) < 4*time.Second {
		t.Fatalf("CommitPrepared returned in %s, want the busy_timeout", time.Since(start))
	}
	if !SQLiteLock(err) || !GlobalWrite(err) {
		t.Fatalf("lock timeout: %v", err)
	}
	_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestInsertStillCommitsOneBatch(t *testing.T) {
	db := openGroupDB(t)
	n, err := db.Insert([]record.Record{{
		Signal: "logs", Name: record.Str("one"), Attributes: map[string]any{}, Resource: map[string]any{},
	}})
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	var wg sync.WaitGroup
	wg.Add(8)
	for i := 0; i < 8; i++ {
		go func() {
			defer wg.Done()
			// Each row is a different record. Identical identifying fields
			// share a dedup_key and the second insert stores nothing.
			if _, err := db.Insert([]record.Record{{
				Signal: "logs", Name: record.Str("m" + string(rune('0'+i))), Attributes: map[string]any{}, Resource: map[string]any{},
			}}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 9 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestCommitPreparedLinkFailureRollsBackTheRows(t *testing.T) {
	db := openGroupDB(t)
	p, err := db.PrepareInsert([]record.Record{{
		Signal: "logs", Name: record.Str("linked"), Attributes: map[string]any{"sdf.event_id": "evt-linked"}, Resource: map[string]any{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	p = p.WithLink(func(tx *Tx) error {
		if err := tx.AppendDecisionEdge(DecisionEdge{
			Relation: "implements", FromKind: "commit", FromRef: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			ToKind: "decision", ToRef: "use-sqlite", RecordedAt: "2026-01-01T00:00:00.000000+00:00",
		}, func(DecisionGraph) error { return nil }); err != nil {
			return err
		}
		return errors.New("boom")
	})
	err = db.CommitPrepared([]PreparedInsert{p})
	if err == nil || err.Error() != "boom" || !IsInsertExecError(err) {
		t.Fatalf("err %v", err)
	}
	rows, err := db.Load()
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows %v %v", rows, err)
	}
	edges, err := db.LoadDecisionEdges()
	if err != nil || len(edges) != 0 {
		t.Fatalf("edges %v %v", edges, err)
	}
}

func openGroupDB(t *testing.T) *Store {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
