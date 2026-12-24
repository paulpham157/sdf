package cli

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

const (
	utf8ReasonSession   = "session-grok-reason-utf8"
	utf8ReasonCap       = 16 << 10
	utf8ReasonAssistant = "assistant text that is not a reasoning block"
)

func TestGrokReasoningCapCutsOnUTF8Boundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_READ_SESSIONS", "")
	t.Setenv("SDF_STORE_CONTENT", "")
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")

	text := strings.Repeat("a", utf8ReasonCap-1) + "€TAIL"
	dir := plantUTF8ReasoningSession(t, home, utf8ReasonSession, grokUTF8ReasoningMessage(text))

	var stdout, stderr bytes.Buffer
	code := mainWith([]string{"ingest-session", "--path", dir, "--db", dbPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sdf ingest-session --path DIR: %d stdout %q stderr %q", code, stdout.String(), stderr.String())
	}

	rows := loadUTF8Reasoning(t, dbPath)
	if len(rows) != 1 {
		t.Fatalf("sdf.session.reasoning rows %d, want 1: %+v", len(rows), rows)
	}
	got := utf8ReasoningText(rows[0])
	if len(got) > utf8ReasonCap {
		t.Fatalf("stored reasoning %d bytes, want at most %d", len(got), utf8ReasonCap)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("stored reasoning is not valid UTF-8 (%d bytes)", len(got))
	}
	if strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("stored reasoning contains U+FFFD (%d bytes)", len(got))
	}
}

func plantUTF8ReasoningSession(t *testing.T, home, sessionID string, value []byte) string {
	t.Helper()
	dir := filepath.Join(home, ".grok", "agent-host", "sessions", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("{\"schemaVersion\":1,\"sessionId\":%s}\n", utf8JSONString(sessionID))
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	writeUTF8SessionSQLite(t, filepath.Join(dir, "session.sqlite"), value)
	return dir
}

func utf8JSONString(s string) string {
	body, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(body)
}

func writeUTF8SessionSQLite(t *testing.T, path string, value []byte) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`,
		`CREATE TABLE cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256(append(append([]byte{}, value...), 0))
	key := "agentKv:blob:" + hex.EncodeToString(sum[:])
	if _, err := db.Exec(`INSERT INTO cursorDiskKV(key, value) VALUES (?, ?)`, key, value); err != nil {
		t.Fatal(err)
	}
}

func grokUTF8ReasoningMessage(text string) []byte {
	body, err := json.Marshal(map[string]any{
		"role": "assistant",
		"id":   "1",
		"content": []any{
			map[string]any{"type": "reasoning", "text": text, "providerOptions": map[string]any{}},
			map[string]any{"type": "text", "text": utf8ReasonAssistant},
		},
		"providerOptions": map[string]any{},
	})
	if err != nil {
		panic(err)
	}
	return body
}

func loadUTF8Reasoning(t *testing.T, dbPath string) []record.Record {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []record.Record
	for _, row := range rows {
		if row.Name != nil && *row.Name == "sdf.session.reasoning" {
			out = append(out, row)
		}
	}
	return out
}

func utf8ReasoningText(row record.Record) string {
	if row.Attributes == nil {
		return ""
	}
	s, _ := row.Attributes["reasoning"].(string)
	return s
}
