package server

import (
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

func TestBatchExecErrorReplaysInOrder(t *testing.T) {
	db := openCommitDB(t)
	var n atomic.Int32
	db.SetInsertStmtHook(func() error {
		if n.Add(1) == 1 {
			return errors.New("forced exec")
		}
		return nil
	})
	c := newCommitter(db, nil, nil)
	t.Cleanup(func() { c.Close() })
	items := make([]commitItem, 3)
	for i, name := range []string{"a", "b", "c"} {
		p, err := db.PrepareInsert([]record.Record{{
			Signal: "logs", Name: record.Str(name), Attributes: map[string]any{}, Resource: map[string]any{},
		}})
		if err != nil {
			t.Fatal(err)
		}
		items[i] = commitItem{prep: p, rows: p.Rows(), done: make(chan error, 1)}
	}
	c.commit(items)
	for i, it := range items {
		if err := <-it.done; err != nil {
			t.Fatalf("item %d: %v", i, err)
		}
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("stored %d", len(rows))
	}
	for i, name := range []string{"a", "b", "c"} {
		if rows[i].Name == nil || *rows[i].Name != name {
			t.Fatalf("row %d %v", i, rows[i].Name)
		}
		if i > 0 && rows[i].ID != rows[i-1].ID+1 {
			t.Fatalf("ids %d %d", rows[i-1].ID, rows[i].ID)
		}
	}
	if n.Load() < 4 {
		t.Fatalf("hook calls %d, want the failed batch plus one call per replay", n.Load())
	}
}

func TestGlobalWriteIsNotReplayed(t *testing.T) {
	for _, code := range []int{5, 6, 10, 13} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			db := openCommitDB(t)
			var n atomic.Int32
			db.SetInsertStmtHook(func() error {
				n.Add(1)
				return codedError{code: code}
			})
			c := newCommitter(db, nil, nil)
			t.Cleanup(func() { c.Close() })
			items := make([]commitItem, 3)
			for i, name := range []string{"a", "b", "c"} {
				p, err := db.PrepareInsert([]record.Record{{
					Signal: "logs", Name: record.Str(name), Attributes: map[string]any{}, Resource: map[string]any{},
				}})
				if err != nil {
					t.Fatal(err)
				}
				items[i] = commitItem{prep: p, rows: p.Rows(), done: make(chan error, 1)}
			}
			c.commit(items)
			if n.Load() != 1 {
				t.Fatalf("hook calls %d, a lock or global error must not replay", n.Load())
			}
			for i, it := range items {
				err := <-it.done
				if !store.GlobalWrite(err) {
					t.Fatalf("item %d: %v", i, err)
				}
			}
			rows, err := db.Load()
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 0 {
				t.Fatalf("stored %d", len(rows))
			}
		})
	}
}

type codedError struct{ code int }

func (e codedError) Error() string { return "database is locked" }
func (e codedError) Code() int     { return e.code }

func TestCommitErrorIsReturnedToEveryCaller(t *testing.T) {
	db := openCommitDB(t)
	c := newCommitter(db, nil, nil)
	t.Cleanup(func() { c.Close() })
	items := make([]commitItem, 2)
	for i, name := range []string{"a", "b"} {
		p, err := db.PrepareInsert([]record.Record{{
			Signal: "logs", Name: record.Str(name), Attributes: map[string]any{}, Resource: map[string]any{},
		}})
		if err != nil {
			t.Fatal(err)
		}
		items[i] = commitItem{prep: p, rows: p.Rows(), done: make(chan error, 1)}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	c.commit(items)
	for i, it := range items {
		err := <-it.done
		if err == nil {
			t.Fatalf("item %d committed after the database closed", i)
		}
		if store.IsInsertExecError(err) {
			t.Fatalf("item %d: begin/commit failure looked like a statement error: %v", i, err)
		}
	}
}

func TestSubmitDuringShutdownDoesNotPanic(t *testing.T) {
	db := openCommitDB(t)
	srv := &Server{Host: "127.0.0.1", HTTPPort: 0, GRPCPort: 0, Store: db, Quiet: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	p, err := db.PrepareInsert([]record.Record{{
		Signal: "logs", Name: record.Str("n"), Attributes: map[string]any{"k": "v"}, Resource: map[string]any{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(32)
	for i := 0; i < 32; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				_ = srv.submit(p)
			}
		}()
	}
	srv.Shutdown()
	wg.Wait()
	if err := srv.submit(p); !errors.Is(err, errStopping) {
		t.Fatalf("submit after close: %v", err)
	}
}

func openCommitDB(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
