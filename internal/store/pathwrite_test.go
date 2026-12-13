package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestPutPathWriteAndList(t *testing.T) {
	db := openTestDB(t)
	when := time.Date(2026, 12, 12, 14, 59, 0, 0, time.UTC)
	row := PathWrite{
		Agent:     "claude-code",
		SessionID: "session-claude-a",
		Repo:      "/tmp/proj",
		Branch:    "main",
		Path:      "receiver.go",
		Written:   &when,
	}
	if err := db.PutPathWrite(row); err != nil {
		t.Fatal(err)
	}
	if err := db.PutPathWrite(row); err != nil {
		t.Fatal(err)
	}
	got, err := db.PathWrites()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rows %d, want 1 after a second identical put", len(got))
	}
	if got[0].Agent != row.Agent || got[0].SessionID != row.SessionID || got[0].Repo != row.Repo || got[0].Branch != row.Branch || got[0].Path != row.Path {
		t.Fatalf("%+v", got[0])
	}
	if got[0].Written == nil || !got[0].Written.Equal(when) {
		t.Fatalf("written %+v", got[0].Written)
	}
}

func TestPathWriteWarningsOverlap(t *testing.T) {
	db := openTestDB(t)
	base := time.Date(2026, 12, 12, 14, 59, 0, 0, time.UTC)
	later := base.Add(2 * time.Minute)
	far := base.Add(2 * time.Hour)
	none := PathWrite{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Branch: "main", Path: "receiver.go", Written: &base}
	pair := none
	pair.SessionID = "session-claude-b"
	pair.Branch = "other"
	pair.Written = &later
	third := none
	third.SessionID = "session-claude-c"
	third.Written = &base
	quietFile := none
	quietFile.Path = "other.go"
	quietFile.SessionID = "session-claude-d"
	quietFile.Written = &later
	distant := none
	distant.Path = "far.go"
	distant.SessionID = "session-claude-e"
	distant.Written = &far
	same := none
	same.Path = "twice.go"
	untimed := none
	untimed.Path = "notime.go"
	untimed.SessionID = "session-claude-f"
	untimed.Written = nil
	untimedMate := untimed
	untimedMate.SessionID = "session-claude-g"
	untimedMate.Written = &base
	for _, row := range []PathWrite{none, pair, third, quietFile, distant, same, untimed, untimedMate} {
		if err := db.PutPathWrite(row); err != nil {
			t.Fatal(err)
		}
	}
	warns, err := db.PathWriteWarnings(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 {
		t.Fatalf("warnings %d, want 1: %+v", len(warns), warns)
	}
	w := warns[0]
	if w.Repo != "/tmp/proj" || w.Path != "receiver.go" {
		t.Fatalf("%+v", w)
	}
	if len(w.SessionIDs) != 3 || w.SessionIDs[0] != "session-claude-a" || w.SessionIDs[1] != "session-claude-b" || w.SessionIDs[2] != "session-claude-c" {
		t.Fatalf("sessions %+v", w.SessionIDs)
	}
}

func TestDeletePathWrites(t *testing.T) {
	db := openTestDB(t)
	when := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	if err := db.PutPathWrite(PathWrite{Agent: "grok", SessionID: "session-grok-a", Repo: "/tmp/proj", Path: "receiver.go", Written: &when}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeletePathWrites(); err != nil {
		t.Fatal(err)
	}
	got, err := db.PathWrites()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("rows left %d", len(got))
	}
}

func openTestDB(t *testing.T) *Store {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
