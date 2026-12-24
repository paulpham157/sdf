package sessionread

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBookmarkSnapshotRestorePollSkipsJSONLHistory fails when BookmarkUnseen,
// Snapshot, or Restore is missing or a no-op: a Poll after a simulated
// restart would then re-read the historical lines.
func TestBookmarkSnapshotRestorePollSkipsJSONLHistory(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl")
	writeFile(t, path, claudeLines(
		assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "history-a.go"}),
		assistant("session-claude-a", "2026-12-12T14:59:01Z", "Write", map[string]any{"file_path": "history-b.go"}),
	))

	var tail Tail
	if err := tail.BookmarkUnseen(home, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	snap := tail.Snapshot()
	if !snapshotHasJSONLEnd(snap, path, info.Size()) {
		t.Fatalf("B1: Snapshot after BookmarkUnseen has no jsonl cursor at size %d: %+v", info.Size(), snap)
	}

	var restarted Tail
	restarted.Restore(snap)
	got, err := restarted.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if writesContainPath(got, "history-a.go") || writesContainPath(got, "history-b.go") {
		t.Fatalf("B1: Poll after BookmarkUnseen, Snapshot, and Restore re-read history: %+v", got)
	}
	if len(got) != 0 {
		t.Fatalf("B1: Poll after restore returned %+v, want no historical lines", got)
	}

	appendJSONL(t, path, assistant("session-claude-a", "2026-12-12T14:59:02Z", "Write", map[string]any{"file_path": "live.go"}))
	got, err = restarted.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if writesContainPath(got, "history-a.go") || writesContainPath(got, "history-b.go") {
		t.Fatalf("B1: Poll after append re-read history: %+v", got)
	}
	if len(got) != 1 || got[0].Path != "live.go" {
		t.Fatalf("B1: Poll after append %+v, want only the line appended after the bookmark", got)
	}
}

func snapshotHasJSONLEnd(snap []Cursor, path string, size int64) bool {
	for _, c := range snap {
		if c.Path == path && c.Offset == size {
			return true
		}
	}
	return false
}

func writesContainPath(writes []Write, path string) bool {
	for _, w := range writes {
		if w.Path == path {
			return true
		}
	}
	return false
}

func appendJSONL(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}
