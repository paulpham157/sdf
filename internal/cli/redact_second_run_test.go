package cli_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

var redactBytesRE = regexp.MustCompile(`(\d+) bytes before, (\d+) bytes after`)

func TestSelectiveRedactSecondRunLeavesFirstBackup(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	writeRawContentStore(t, dbPath, false)

	first := run(t, "redact", "--db", dbPath)
	if first.code != 0 {
		t.Fatalf("first redact: %d %s%s", first.code, first.stdout, first.stderr)
	}
	bakPath := dbPath + ".bak"
	bakBefore, err := os.ReadFile(bakPath)
	if err != nil {
		t.Fatalf("first redact wrote no sibling backup: %v", err)
	}
	if !strings.Contains(string(bakBefore), selReadOut) {
		t.Fatal("first backup does not hold the raw pre-redact marker")
	}
	recordsBefore := storeBlob(t, dbPath)

	second := run(t, "redact", "--db", dbPath)
	if second.code != 0 {
		t.Fatalf("second redact: %d %s%s", second.code, second.stdout, second.stderr)
	}
	if !strings.Contains(second.stdout, "0 of ") || !strings.Contains(second.stdout, "rows scrubbed") {
		t.Fatalf("second redact did not print 0 rows scrubbed: %q", second.stdout)
	}
	recordsAfter := storeBlob(t, dbPath)
	if recordsBefore != recordsAfter {
		t.Fatal("second sdf redact changed stored rows")
	}

	bakAfter, err := os.ReadFile(bakPath)
	if err != nil {
		t.Fatalf("sibling backup missing after second redact: %v", err)
	}
	if string(bakAfter) != string(bakBefore) {
		t.Fatal("second sdf redact overwrote the first sibling backup")
	}
	if !strings.Contains(string(bakAfter), selReadOut) {
		t.Fatal("sibling backup lost the raw pre-redact marker after the second run")
	}
}

func TestSelectiveRedactBytesBeforeMatchesCheckpointedBackup(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "live.sqlite")
	writeRawContentStore(t, src, true)

	live, err := store.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if _, err := liveSQL(t, src, `PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	insertBulkyRawRows(t, src, 40)

	walInfo, err := os.Stat(src + "-wal")
	if err != nil {
		t.Fatalf("dirty WAL was not created: %v", err)
	}
	if walInfo.Size() == 0 {
		t.Fatal("dirty WAL is empty")
	}
	mainInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(dir, "telemetry.sqlite")
	copySQLiteWithWAL(t, src, dbPath)

	out := run(t, "redact", "--db", dbPath)
	if out.code != 0 {
		t.Fatalf("sdf redact: %d %s%s", out.code, out.stdout, out.stderr)
	}
	m := redactBytesRE.FindStringSubmatch(out.stdout)
	if m == nil {
		t.Fatalf("sdf redact did not print bytes before and after: %q", out.stdout)
	}
	var printedBefore, printedAfter int
	if _, err := fmt.Sscanf(m[1], "%d", &printedBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscanf(m[2], "%d", &printedAfter); err != nil {
		t.Fatal(err)
	}

	bak, err := os.ReadFile(dbPath + ".bak")
	if err != nil {
		t.Fatalf("sdf redact wrote no sibling backup: %v", err)
	}
	if printedBefore != len(bak) {
		t.Fatalf("bytes before %d != sibling backup %d (main file was %d, wal %d)", printedBefore, len(bak), mainInfo.Size(), walInfo.Size())
	}
	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Size() >= int64(printedBefore) {
		t.Fatalf("store did not shrink: before %d after %d", printedBefore, afterInfo.Size())
	}
	if printedAfter >= printedBefore {
		t.Fatalf("printed sizes do not show a shrink: %d bytes before, %d bytes after", printedBefore, printedAfter)
	}
}

func liveSQL(t *testing.T, path, query string) (sql.Result, error) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return db.Exec(query)
}

func insertBulkyRawRows(t *testing.T, dbPath string, n int) {
	t.Helper()
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	payload := selReadOut + strings.Repeat("Z", 24*1024)
	for i := 0; i < n; i++ {
		attrs := map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_result",
			"tool_name": "read_file", "tool_use_id": fmt.Sprintf("wal-bulk-%d", i),
			"success": true, "tool_output": payload, "sdf.content": "kept",
		}
		body, err := json.Marshal(attrs)
		if err != nil {
			t.Fatal(err)
		}
		resource, _ := json.Marshal(map[string]any{"service.name": "grok-cli"})
		if _, err := raw.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, time_unix_nano, attributes_json, resource_json, body)
			VALUES ('2026-12-09T12:00:00Z', 'logs', 'grok-cli', ?, ?, 1, ?, ?, ?)`,
			selSession, "grok_code.tool_result", string(body), string(resource), "grok_code.tool_result"); err != nil {
			t.Fatal(err)
		}
	}
}

func copySQLiteWithWAL(t *testing.T, src, dest string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, err := os.ReadFile(src + suffix)
		if err != nil {
			if suffix == "-shm" && os.IsNotExist(err) {
				continue
			}
			t.Fatalf("copy %s: %v", src+suffix, err)
		}
		if err := os.WriteFile(dest+suffix, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
