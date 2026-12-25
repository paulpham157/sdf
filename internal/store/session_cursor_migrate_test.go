package store_test

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

// TestSessionCursorMigrationIsAdditiveAndIdempotent opens a Python-written
// database twice. The first open adds a session-reader cursor table; the
// second changes nothing. The table holds path, size, mtime, offset or
// rowid, order, and WAL stats so a restart can resume without re-scanning.
func TestSessionCursorMigrationIsAdditiveAndIdempotent(t *testing.T) {
	path := copyPythonDB(t)
	if name := sessionCursorTable(t, path); name != "" {
		t.Fatalf("fixture already has cursor table %s", name)
	}
	var snapshots []map[string]string
	for i := 0; i < 2; i++ {
		s, err := store.Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
		snapshots = append(snapshots, tables(t, path))
	}
	name := sessionCursorTable(t, path)
	if name == "" {
		t.Fatal("session-reader cursor table was not created")
	}
	assertSessionCursorColumns(t, path, name)
	if !reflect.DeepEqual(snapshots[0], snapshots[1]) {
		t.Fatalf("second open changed the schema:\n%v\n%v", snapshots[0], snapshots[1])
	}
	// Additive: on a file already migrated except for the cursor table,
	// Open adds that table and leaves every other definition the same.
	// The first Open also adds columns to records, so the baseline is the
	// fully migrated file, not the raw fixture.
	dropSessionCursorTable(t, path, name)
	without := tables(t, path)
	s0, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s0.Close(); err != nil {
		t.Fatal(err)
	}
	with := tables(t, path)
	delete(with, name)
	if !reflect.DeepEqual(without, with) {
		t.Fatalf("the migration changed another table:\n%v\n%v", without, with)
	}

	fresh := filepath.Join(t.TempDir(), "db.sqlite")
	s, err := store.Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	name = sessionCursorTable(t, fresh)
	if name == "" {
		t.Fatal("session-reader cursor table was not created")
	}
	assertSessionCursorColumns(t, fresh, name)
}

func dropSessionCursorTable(t *testing.T, path, table string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	quoted := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
	if _, err := db.Exec(`DROP TABLE ` + quoted); err != nil {
		t.Fatal(err)
	}
}

func sessionCursorTable(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		cols := tableColumnSet(t, db, name)
		if cols["path"] && cols["size"] && cols["mtime"] && (cols["offset"] || cols["rowid"]) {
			found = append(found, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		return ""
	}
	if len(found) > 1 {
		t.Fatalf("more than one cursor table: %v", found)
	}
	return found[0]
}

func assertSessionCursorColumns(t *testing.T, path, table string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cols := tableColumnSet(t, db, table)
	for _, want := range []string{"path", "size", "mtime", "order"} {
		if !cols[want] {
			t.Fatalf("cursor table %s missing column %s: %v", table, want, cols)
		}
	}
	if !cols["offset"] && !cols["rowid"] {
		t.Fatalf("cursor table %s missing offset/rowid: %v", table, cols)
	}
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(ddl), "wal") {
		hasWALCol := false
		for name := range cols {
			if strings.Contains(strings.ToLower(name), "wal") {
				hasWALCol = true
				break
			}
		}
		if !hasWALCol {
			t.Fatalf("cursor table %s stores no WAL stats: %s", table, ddl)
		}
	}
}

func tableColumnSet(t *testing.T, db *sql.DB, table string) map[string]bool {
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
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
