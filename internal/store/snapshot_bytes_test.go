package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/record"
)

func TestSnapshotBytesIncludesUncheckpointedWALRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	want := []string{"snap-row-a", "snap-row-b", "snap-row-c"}
	var recs []record.Record
	for _, prompt := range want {
		recs = append(recs, record.Record{
			Signal:      "logs",
			ServiceName: record.Str("grok-cli"),
			SessionID:   record.Str("sess-snap"),
			Name:        record.Str("grok_code.user_prompt"),
			Body:        record.Str("grok_code.user_prompt"),
			Attributes: map[string]any{
				"session.id": "sess-snap", "event.name": "grok_code.user_prompt",
				"prompt": prompt, "user_prompt": prompt,
			},
			Resource: map[string]any{"service.name": "grok-cli"},
		})
	}
	if _, err := s.Insert(recs); err != nil {
		t.Fatal(err)
	}

	snap, err := SnapshotBytes(path)
	if err != nil {
		t.Fatalf("SnapshotBytes: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("SnapshotBytes returned nothing")
	}

	copyPath := filepath.Join(t.TempDir(), "snap.sqlite")
	if err := os.WriteFile(copyPath, snap, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	rows, err := db.Query(`SELECT attributes_json FROM records ORDER BY id`)
	if err != nil {
		t.Fatalf("snapshot is not a readable sqlite database: %v", err)
	}
	defer rows.Close()
	got := map[string]bool{}
	n := 0
	for rows.Next() {
		var attrs string
		if err := rows.Scan(&attrs); err != nil {
			t.Fatal(err)
		}
		n++
		for _, prompt := range want {
			if strings.Contains(attrs, prompt) {
				got[prompt] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(want) {
		t.Fatalf("snapshot holds %d rows, want %d", n, len(want))
	}
	for _, prompt := range want {
		if !got[prompt] {
			t.Fatalf("snapshot is missing inserted row %q", prompt)
		}
	}
}
