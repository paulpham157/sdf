package sessionread

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const (
	pollReasonSession = "session-grok-reason-poll"
	pollReasonFirst   = "first reasoning block"
	pollReasonSecond  = "second reasoning block"
)

func TestPollReasoningSkipsUnchangedSessionSQLite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 0 does not make a file unreadable for root")
	}

	t.Run("main", func(t *testing.T) {
		home, path, _ := plantPollSession(t, "", []string{pollReasonFirst})
		assertUnchangedPollDoesNotReopen(t, home, path)
	})
	t.Run("wal", func(t *testing.T) {
		home, path, _ := plantPollSession(t, "WAL", []string{pollReasonFirst})
		if _, err := os.Stat(path + "-wal"); err != nil {
			t.Fatalf("session.sqlite-wal missing after WAL write: %v", err)
		}
		assertUnchangedPollDoesNotReopen(t, home, path)
	})
}

func TestPollReasoningPicksUpSessionSQLiteWrite(t *testing.T) {
	home, path, _ := plantPollSession(t, "", []string{pollReasonFirst})
	var tail Tail
	first, skips, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(skips) != 0 {
		t.Fatalf("first poll skips %+v", skips)
	}
	if len(first) != 1 || first[0].Text != pollReasonFirst {
		t.Fatalf("first poll %+v, want %q", first, pollReasonFirst)
	}
	tail.CommitReasoning()

	appendPollReasoning(t, path, "", pollReasonSecond, 1)
	got, skips, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(skips) != 0 {
		t.Fatalf("poll after session.sqlite write skips %+v", skips)
	}
	if len(got) != 1 || got[0].Text != pollReasonSecond || got[0].Order != 1 {
		t.Fatalf("poll after session.sqlite write %+v, want %q", got, pollReasonSecond)
	}
}

func TestPollReasoningPicksUpSessionWALWrite(t *testing.T) {
	home, path, writer := plantPollSession(t, "WAL", []string{pollReasonFirst})

	var tail Tail
	first, skips, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(skips) != 0 {
		t.Fatalf("first poll skips %+v", skips)
	}
	if len(first) != 1 || first[0].Text != pollReasonFirst {
		t.Fatalf("first poll %+v, want %q", first, pollReasonFirst)
	}
	tail.CommitReasoning()

	mainBefore, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	walBefore, err := os.Stat(path + "-wal")
	if err != nil {
		t.Fatalf("session.sqlite-wal missing before WAL write: %v", err)
	}
	insertPollReasoning(t, writer, pollReasonSecond, 1)
	mainAfter, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	walAfter, err := os.Stat(path + "-wal")
	if err != nil {
		t.Fatalf("session.sqlite-wal missing after WAL write: %v", err)
	}
	if mainAfter.Size() != mainBefore.Size() || !mainAfter.ModTime().Equal(mainBefore.ModTime()) {
		t.Fatalf("WAL write changed session.sqlite size/mtime (%d %s -> %d %s); the new row must land in session.sqlite-wal",
			mainBefore.Size(), mainBefore.ModTime().Format(time.RFC3339Nano),
			mainAfter.Size(), mainAfter.ModTime().Format(time.RFC3339Nano))
	}
	if walAfter.Size() == walBefore.Size() && walAfter.ModTime().Equal(walBefore.ModTime()) {
		t.Fatal("WAL write left session.sqlite-wal size and mtime unchanged")
	}

	got, skips, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(skips) != 0 {
		t.Fatalf("poll after session.sqlite-wal write skips %+v", skips)
	}
	if len(got) != 1 || got[0].Text != pollReasonSecond || got[0].Order != 1 {
		t.Fatalf("poll after session.sqlite-wal write %+v, want %q", got, pollReasonSecond)
	}
}

func assertUnchangedPollDoesNotReopen(t *testing.T, home, path string) {
	t.Helper()
	var tail Tail
	first, skips, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(skips) != 0 {
		t.Fatalf("first poll skips %+v", skips)
	}
	if len(first) != 1 || first[0].Text != pollReasonFirst {
		t.Fatalf("first poll %+v, want %q", first, pollReasonFirst)
	}
	tail.CommitReasoning()

	makeUnreadableKeepingStat(t, path)
	if _, err := os.Stat(path + "-wal"); err == nil {
		makeUnreadableKeepingStat(t, path+"-wal")
	}

	got, skips, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(skips) != 0 {
		t.Fatalf("second PollReasoning re-opened an unchanged session.sqlite: %+v", skips)
	}
	if len(got) != 0 {
		t.Fatalf("second poll of unchanged session.sqlite returned %+v", got)
	}
}

func makeUnreadableKeepingStat(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(path, info.Mode())
	})
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		t.Fatalf("%s size/mtime changed after chmod: %d %s -> %d %s",
			path, info.Size(), info.ModTime().Format(time.RFC3339Nano),
			after.Size(), after.ModTime().Format(time.RFC3339Nano))
	}
}

func plantPollSession(t *testing.T, journal string, texts []string) (home, path string, db *sql.DB) {
	t.Helper()
	home = t.TempDir()
	dir := filepath.Join(home, ".grok", "agent-host", "sessions", pollReasonSession)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := "{\"schemaVersion\":1,\"sessionId\":\"" + pollReasonSession + "\"}\n"
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "session.sqlite")
	db = openPollSession(t, path, journal)
	for i, text := range texts {
		insertPollReasoning(t, db, text, i)
	}
	if journal != "WAL" {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return home, path, nil
	}
	t.Cleanup(func() { _ = db.Close() })
	return home, path, db
}

func openPollSession(t *testing.T, path, journal string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if journal != "" {
		var mode string
		if err := db.QueryRow(`PRAGMA journal_mode = ` + journal).Scan(&mode); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if mode != "wal" && journal == "WAL" {
			_ = db.Close()
			t.Fatalf("journal_mode %q, want wal", mode)
		}
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`,
		`CREATE TABLE IF NOT EXISTS cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	return db
}

func appendPollReasoning(t *testing.T, path, journal, text string, i int) {
	t.Helper()
	db := openPollSession(t, path, journal)
	defer db.Close()
	insertPollReasoning(t, db, text, i)
}

func insertPollReasoning(t *testing.T, db *sql.DB, text string, i int) {
	t.Helper()
	value := pollReasoningMessage(text)
	sum := sha256.Sum256(append(append([]byte{}, value...), byte(i)))
	key := "agentKv:blob:" + hex.EncodeToString(sum[:])
	if _, err := db.Exec(`INSERT INTO cursorDiskKV(key, value) VALUES (?, ?)`, key, value); err != nil {
		t.Fatal(err)
	}
}

func pollReasoningMessage(text string) []byte {
	body, err := json.Marshal(map[string]any{
		"role": "assistant",
		"content": []any{
			map[string]any{"type": "reasoning", "text": text},
		},
	})
	if err != nil {
		panic(err)
	}
	return body
}
