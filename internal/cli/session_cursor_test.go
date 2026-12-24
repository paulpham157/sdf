package cli_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

const (
	cursorClaudeSession = "session-claude-cursor"
	cursorGrokSession   = "session-grok-cursor"
	cursorReasonSession = "session-grok-reason-cursor"
	cursorReasonHist    = "historical reasoning block"
	cursorReasonLive    = "live reasoning block"
	cursorHistPath      = "historical.go"
	cursorLivePath      = "live.go"
)

func TestServeBookmarksExistingSessionsAndStoresNoHistory(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	claude, grok, sqlitePath := plantCursorHistory(t, home)

	_, done := startServeArgs(t, "--db", dbPath)
	waitForStartupTail(t, dbPath)
	stopServe(t, done)

	if n := pathWriteCount(t, dbPath); n != 0 {
		t.Fatalf("startup stored %d historical path_writes, want 0", n)
	}
	if rows := loadReasoning(t, dbPath); len(rows) != 0 {
		t.Fatalf("startup stored %d historical sdf.session.reasoning rows, want 0: %+v", len(rows), rows)
	}
	assertJSONLCursorAtEnd(t, dbPath, claude)
	assertJSONLCursorAtEnd(t, dbPath, grok)
	assertSQLiteCursorAtEnd(t, dbPath, sqlitePath)

	_, done = startServeArgs(t, "--db", dbPath)
	appendCursorJSONL(t, claude, cursorClaudeSession, cursorLivePath)
	appendCursorJSONL(t, grok, "", cursorLivePath)
	appendCursorReasoning(t, sqlitePath, cursorReasonLive, 1)
	waitForPathWrite(t, dbPath, cursorLivePath)
	rows := waitForReasoning(t, dbPath, 1)
	stopServe(t, done)

	if pathWriteHas(t, dbPath, cursorHistPath) {
		t.Fatal("append poll stored the historical path write")
	}
	if !pathWriteHas(t, dbPath, cursorLivePath) {
		t.Fatal("append poll did not store the new path write")
	}
	if len(rows) != 1 || reasoningText(rows[0]) != cursorReasonLive {
		t.Fatalf("append poll reasoning %+v, want only %q", rows, cursorReasonLive)
	}
}

func TestServeRestartSkipsUnchangedSessionFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 0 does not make a file unreadable for root")
	}
	home, dbPath := isolateReasonHome(t)
	claude, grok, sqlitePath := plantCursorHistory(t, home)

	_, done := startServeArgs(t, "--db", dbPath)
	waitForStartupTail(t, dbPath)
	stopServe(t, done)

	makeCursorUnreadable(t, claude)
	makeCursorUnreadable(t, grok)
	makeCursorUnreadable(t, sqlitePath)

	base, logs, stop := startServeProc(t, home, dbPath)
	defer stop()
	time.Sleep(2500 * time.Millisecond)
	if got := getFresh(t, base+"/health"); got != 200 {
		t.Fatalf("health %d after restart over unreadable session files", got)
	}
	logText := logs.String()
	for _, path := range []string{claude, grok, sqlitePath} {
		if strings.Contains(logText, path) {
			t.Fatalf("restart re-opened unchanged %s:\n%s", path, logText)
		}
	}
	if strings.Contains(strings.ToLower(logText), "permission denied") {
		t.Fatalf("restart re-read an unchanged session file:\n%s", logText)
	}
	if n := pathWriteCount(t, dbPath); n != 0 {
		t.Fatalf("restart stored %d path_writes, want 0", n)
	}
	if rows := loadReasoning(t, dbPath); len(rows) != 0 {
		t.Fatalf("restart stored %d reasoning rows, want 0", len(rows))
	}
}

func TestServeIngestsSessionFilesCreatedAfterStart(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	_, done := startServeArgs(t, "--db", dbPath)
	plantCursorHistory(t, home)
	waitForPathWrite(t, dbPath, cursorHistPath)
	rows := waitForReasoning(t, dbPath, 1)
	stopServe(t, done)
	if reasoningText(rows[0]) != cursorReasonHist {
		t.Fatalf("live session reasoning %q, want %q", reasoningText(rows[0]), cursorReasonHist)
	}
}

func TestImportSessionsBackfillsHistoryAndIsIdempotent(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	claude, grok, sqlitePath := plantCursorHistory(t, home)

	first := run(t, "import-sessions", "--db", dbPath)
	if first.code != 0 {
		t.Fatalf("sdf import-sessions --db PATH: %d stdout %q stderr %q", first.code, first.stdout, first.stderr)
	}
	if !pathWriteHas(t, dbPath, cursorHistPath) {
		t.Fatal("import-sessions stored no historical path_writes")
	}
	rows := loadReasoning(t, dbPath)
	if len(rows) != 1 || reasoningText(rows[0]) != cursorReasonHist {
		t.Fatalf("import-sessions reasoning %+v, want %q", rows, cursorReasonHist)
	}
	assertJSONLCursorAtEnd(t, dbPath, claude)
	assertJSONLCursorAtEnd(t, dbPath, grok)
	assertSQLiteCursorAtEnd(t, dbPath, sqlitePath)
	writes := pathWriteCount(t, dbPath)
	reasonN := len(rows)

	second := run(t, "import-sessions", "--db", dbPath)
	if second.code != 0 {
		t.Fatalf("second sdf import-sessions: %d stdout %q stderr %q", second.code, second.stdout, second.stderr)
	}
	if pathWriteCount(t, dbPath) != writes {
		t.Fatalf("second import-sessions stored extra path_writes: %d then %d", writes, pathWriteCount(t, dbPath))
	}
	if got := loadReasoning(t, dbPath); len(got) != reasonN {
		t.Fatalf("second import-sessions stored %d reasoning rows, want %d", len(got), reasonN)
	}

	_, done := startServeArgs(t, "--db", dbPath)
	time.Sleep(2500 * time.Millisecond)
	if pathWriteCount(t, dbPath) != writes {
		t.Fatalf("serve after import re-read history: path_writes %d, want %d", pathWriteCount(t, dbPath), writes)
	}
	if got := loadReasoning(t, dbPath); len(got) != reasonN {
		t.Fatalf("serve after import re-read history: reasoning %d, want %d", len(got), reasonN)
	}
	appendCursorJSONL(t, claude, cursorClaudeSession, cursorLivePath)
	appendCursorReasoning(t, sqlitePath, cursorReasonLive, 1)
	waitForPathWrite(t, dbPath, cursorLivePath)
	live := waitForReasoning(t, dbPath, reasonN+1)
	stopServe(t, done)
	if reasoningText(live[len(live)-1]) != cursorReasonLive {
		t.Fatalf("serve after import missed live reasoning: %+v", live)
	}
}

func TestImportSessionsHelp(t *testing.T) {
	out := run(t, "import-sessions", "--help")
	if out.code != 0 {
		t.Fatalf("sdf import-sessions --help: %d %q %q", out.code, out.stdout, out.stderr)
	}
	if !strings.HasPrefix(out.stdout, "usage: sdf import-sessions") {
		t.Fatalf("help %q", out.stdout)
	}
	if !strings.Contains(out.stdout, "--db") {
		t.Fatalf("help missing --db:\n%s", out.stdout)
	}
}

func plantCursorHistory(t *testing.T, home string) (claude, grok, sqlitePath string) {
	t.Helper()
	claude = filepath.Join(home, ".claude", "projects", "-tmp-proj", cursorClaudeSession+".jsonl")
	grok = filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", cursorGrokSession, cursorGrokSession+".jsonl")
	writeCursorFile(t, claude, cursorClaudeLine(cursorClaudeSession, cursorHistPath))
	writeCursorFile(t, grok, cursorGrokLine(cursorHistPath))
	dir := grokSessionDir(home, cursorReasonSession)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSessionMeta(t, dir, cursorReasonSession)
	sqlitePath = filepath.Join(dir, "session.sqlite")
	writeSessionSQLite(t, sqlitePath, [][]byte{grokReasoningMessage(cursorReasonHist)})
	return claude, grok, sqlitePath
}

func cursorClaudeLine(session, path string) string {
	return `{"type":"assistant","sessionId":"` + session + `","timestamp":"2026-12-12T14:59:00Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Write","input":{"file_path":"` + path + `"}}]}}` + "\n"
}

func cursorGrokLine(path string) string {
	return `{"role":"assistant","timestamp":"2026-12-12T15:00:00Z","message":{"content":[{"type":"tool_use","name":"search_replace","input":{"path":"` + path + `","old_string":"a","new_string":"b"}}]}}` + "\n"
}

func writeCursorFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendCursorJSONL(t *testing.T, path, session, filePath string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := cursorGrokLine(filePath)
	if session != "" {
		line = cursorClaudeLine(session, filePath)
	}
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

func appendCursorReasoning(t *testing.T, path, text string, i int) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	value := grokReasoningMessage(text)
	sum := sha256.Sum256(append(append([]byte{}, value...), byte(i)))
	key := "agentKv:blob:" + hex.EncodeToString(sum[:])
	if _, err := db.Exec(`INSERT INTO cursorDiskKV(key, value) VALUES (?, ?)`, key, value); err != nil {
		t.Fatal(err)
	}
}

func waitForStartupTail(t *testing.T, dbPath string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if n := pathWriteCount(t, dbPath); n != 0 {
			t.Fatalf("startup stored %d historical path_writes, want 0", n)
		}
		if rows := loadReasoning(t, dbPath); len(rows) != 0 {
			t.Fatalf("startup stored %d historical sdf.session.reasoning rows, want 0: %+v", len(rows), rows)
		}
		if sessionCursorCount(t, dbPath) >= 3 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for session-reader cursors after startup, got %d", sessionCursorCount(t, dbPath))
}

func sessionCursorCount(t *testing.T, dbPath string) int {
	t.Helper()
	table, db := openCursorTable(t, dbPath)
	if db == nil {
		return 0
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + quoteCursorIdent(table)).Scan(&n); err != nil {
		return 0
	}
	return n
}

func assertJSONLCursorAtEnd(t *testing.T, dbPath, filePath string) {
	t.Helper()
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	table, db := openCursorTable(t, dbPath)
	if db == nil {
		t.Fatal("session-reader cursor table missing")
	}
	defer db.Close()
	cols := cursorColumns(t, db, table)
	if !cols["offset"] {
		t.Fatalf("cursor table %s has no offset column", table)
	}
	var offset int64
	err = db.QueryRow(`SELECT offset FROM `+quoteCursorIdent(table)+` WHERE path = ?`, filePath).Scan(&offset)
	if err != nil {
		t.Fatalf("cursor for %s: %v", filePath, err)
	}
	if offset != info.Size() {
		t.Fatalf("jsonl cursor offset %d, want size %d for %s", offset, info.Size(), filePath)
	}
}

func assertSQLiteCursorAtEnd(t *testing.T, dbPath, filePath string) {
	t.Helper()
	src, err := sql.Open("sqlite", filePath)
	if err != nil {
		t.Fatal(err)
	}
	var max sql.NullInt64
	if err := src.QueryRow(`SELECT MAX(rowid) FROM cursorDiskKV`).Scan(&max); err != nil {
		_ = src.Close()
		t.Fatal(err)
	}
	_ = src.Close()
	if !max.Valid {
		t.Fatal("session.sqlite has no cursorDiskKV rows")
	}
	table, db := openCursorTable(t, dbPath)
	if db == nil {
		t.Fatal("session-reader cursor table missing")
	}
	defer db.Close()
	cols := cursorColumns(t, db, table)
	if !cols["rowid"] {
		t.Fatalf("cursor table %s has no rowid column", table)
	}
	var rowid int64
	err = db.QueryRow(`SELECT rowid FROM `+quoteCursorIdent(table)+` WHERE path = ?`, filePath).Scan(&rowid)
	if err != nil {
		t.Fatalf("cursor for %s: %v", filePath, err)
	}
	if rowid != max.Int64 {
		t.Fatalf("sqlite cursor rowid %d, want MAX(rowid) %d for %s", rowid, max.Int64, filePath)
	}
}

func openCursorTable(t *testing.T, dbPath string) (string, *sql.DB) {
	t.Helper()
	if _, err := os.Stat(dbPath); err != nil {
		return "", nil
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	var found string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			_ = db.Close()
			t.Fatal(err)
		}
		cols := cursorColumns(t, db, name)
		if cols["path"] && cols["size"] && cols["mtime"] && (cols["offset"] || cols["rowid"]) {
			found = name
			break
		}
	}
	_ = rows.Close()
	if found == "" {
		_ = db.Close()
		return "", nil
	}
	return found, db
}

func cursorColumns(t *testing.T, db *sql.DB, table string) map[string]bool {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out[name] = true
	}
	return out
}

func quoteCursorIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func pathWriteCount(t *testing.T, dbPath string) int {
	t.Helper()
	if _, err := os.Stat(dbPath); err != nil {
		return 0
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.PathWrites()
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func pathWriteHas(t *testing.T, dbPath, path string) bool {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.PathWrites()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Path == path {
			return true
		}
	}
	return false
}

func makeCursorUnreadable(t *testing.T, path string) {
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
}
