package sessionread

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

const (
	lockedReasonSession = "session-grok-reason-locked"
	lockedReasonHistA   = "historical reasoning block a"
	lockedReasonHistB   = "historical reasoning block b"
	lockedReasonHistC   = "historical reasoning block c"
	lockedReasonLive    = "live reasoning block after unlock"
)

// TestLockedSessionSQLiteBookmarkIsRetried fails when a session.sqlite held
// under BEGIN EXCLUSIVE is bookmarked as success, dropped, or later read
// from the start so historical blocks are stored.
func TestLockedSessionSQLiteBookmarkIsRetried(t *testing.T) {
	home, path := plantLockedBookmarkSession(t, []string{lockedReasonHistA, lockedReasonHistB, lockedReasonHistC})
	lock := holdExclusive(t, path)

	var tail Tail
	err := tail.BookmarkUnseen(home, nil)
	if err == nil {
		t.Fatal("B3: BookmarkUnseen of a session.sqlite held under BEGIN EXCLUSIVE succeeded, want a failure so the bookmark is retried")
	}

	got, _, pollErr := tail.PollReasoning(home, nil)
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	if reasoningHasAny(got, lockedReasonHistA, lockedReasonHistB, lockedReasonHistC) {
		t.Fatalf("B3: locked session.sqlite stored historical blocks: %+v", got)
	}

	releaseExclusive(t, lock)

	if err := tail.BookmarkUnseen(home, nil); err != nil {
		t.Fatalf("B3: BookmarkUnseen after the lock was released: %v", err)
	}
	got, _, pollErr = tail.PollReasoning(home, nil)
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	tail.CommitReasoning()
	if reasoningHasAny(got, lockedReasonHistA, lockedReasonHistB, lockedReasonHistC) {
		t.Fatalf("B3: after unlock, poll stored historical blocks: %+v", got)
	}
	if len(got) != 0 {
		t.Fatalf("B3: after unlock, poll stored %+v, want 0 historical blocks", got)
	}

	maxRowid := sessionMaxRowid(t, path)
	snap := tail.Snapshot()
	if !snapshotHasSQLiteEnd(snap, path, maxRowid) {
		t.Fatalf("B3: after unlock, saved cursor is not at the current end rowid %d: %+v", maxRowid, snap)
	}

	appendPollReasoning(t, path, "", lockedReasonLive, 3)
	got, _, pollErr = tail.PollReasoning(home, nil)
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	if len(got) != 1 || got[0].Text != lockedReasonLive {
		t.Fatalf("B3: block appended after the retried bookmark %+v, want %q stored", got, lockedReasonLive)
	}
}

func plantLockedBookmarkSession(t *testing.T, texts []string) (home, path string) {
	t.Helper()
	home = t.TempDir()
	dir := filepath.Join(home, ".grok", "agent-host", "sessions", lockedReasonSession)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := "{\"schemaVersion\":1,\"sessionId\":\"" + lockedReasonSession + "\"}\n"
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "session.sqlite")
	db := openPollSession(t, path, "")
	for i, text := range texts {
		insertPollReasoning(t, db, text, i)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return home, path
}

func holdExclusive(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA locking_mode=EXCLUSIVE`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`BEGIN EXCLUSIVE`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	return db
}

func releaseExclusive(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func sessionMaxRowid(t *testing.T, path string) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var max sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(rowid) FROM cursorDiskKV`).Scan(&max); err != nil {
		t.Fatal(err)
	}
	if !max.Valid {
		t.Fatal("session.sqlite has no cursorDiskKV rows")
	}
	return max.Int64
}

func snapshotHasSQLiteEnd(snap []Cursor, path string, rowid int64) bool {
	for _, c := range snap {
		if c.Path == path && c.Rowid == rowid {
			return true
		}
	}
	return false
}

func reasoningHasAny(blocks []Reasoning, texts ...string) bool {
	want := map[string]bool{}
	for _, text := range texts {
		want[text] = true
	}
	for _, b := range blocks {
		if want[b.Text] {
			return true
		}
	}
	return false
}
