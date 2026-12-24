package store_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/paulpham157/sdf/internal/store"
)

// TestLabelsMigrationIsAdditiveAndIdempotent opens a Python-written
// database twice. The first open adds session_labels; the second changes
// nothing. PutSessionLabel is not called: that path also creates the table.
func TestLabelsMigrationIsAdditiveAndIdempotent(t *testing.T) {
	path := copyPythonDB(t)
	before := tables(t, path)
	if _, ok := before["session_labels"]; ok {
		t.Fatal("fixture already has the table")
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
	if _, ok := snapshots[0]["session_labels"]; !ok {
		t.Fatal("session_labels not created")
	}
	if !reflect.DeepEqual(snapshots[0], snapshots[1]) {
		t.Fatalf("second open changed the schema:\n%v\n%v", snapshots[0], snapshots[1])
	}

	fresh := filepath.Join(t.TempDir(), "db.sqlite")
	s, err := store.Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := tables(t, fresh)["session_labels"]; !ok {
		t.Fatal("session_labels not created")
	}
}
