package store_test

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/paulpham157/sdf/internal/store"
)

func TestDecisionEdgeExistsRoundTripAndOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`
		CREATE TABLE decision_edges (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			relation TEXT NOT NULL,
			from_kind TEXT NOT NULL,
			from_ref TEXT NOT NULL,
			to_kind TEXT NOT NULL,
			to_ref TEXT NOT NULL,
			recorded_at TEXT NOT NULL
		);
		INSERT INTO decision_edges (relation, from_kind, from_ref, to_kind, to_ref, recorded_at)
		VALUES ('implements', 'commit', 'abc', 'decision', 'old', '2026-01-01T00:00:00.000000+00:00');
	`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	ro, err := store.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	edges, err := ro.LoadDecisionEdges()
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].FromRef != "abc" || edges[0].Exists != nil {
		t.Fatalf("%+v", edges)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("read-only open wrote the old file")
	}

	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	legacy, err := s.LoadDecisionEdges()
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy) != 1 || legacy[0].Exists != nil || legacy[0].ExistsUnchecked {
		t.Fatalf("migrated legacy row %+v", legacy)
	}
	no := false
	yes := true
	for _, e := range []store.DecisionEdge{
		{Relation: "implements", FromKind: "commit", FromRef: "no", ToKind: "decision", ToRef: "d", RecordedAt: "2026-01-02T00:00:00.000000+00:00", Exists: &no},
		{Relation: "implements", FromKind: "commit", FromRef: "yes", ToKind: "decision", ToRef: "d", RecordedAt: "2026-01-03T00:00:00.000000+00:00", Exists: &yes},
		{Relation: "implements", FromKind: "session", FromRef: "s", ToKind: "decision", ToRef: "d", RecordedAt: "2026-01-04T00:00:00.000000+00:00"},
		{Relation: "implements", FromKind: "commit", FromRef: "skip", ToKind: "decision", ToRef: "d", RecordedAt: "2026-01-05T00:00:00.000000+00:00", Exists: &no, ExistsUnchecked: true},
	} {
		if err := s.AppendDecisionEdge(e, func(store.DecisionGraph) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LoadDecisionEdges()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("%d edges", len(got))
	}
	if got[1].Exists == nil || *got[1].Exists || got[1].ExistsUnchecked {
		t.Fatalf("false flag %+v", got[1])
	}
	if got[2].Exists == nil || !*got[2].Exists || got[2].ExistsUnchecked {
		t.Fatalf("true flag %+v", got[2])
	}
	if got[3].Exists != nil || got[3].ExistsUnchecked {
		t.Fatalf("unset flag %+v", got[3])
	}
	if got[4].Exists == nil || *got[4].Exists || !got[4].ExistsUnchecked {
		t.Fatalf("not-checked flag %+v", got[4])
	}
}
