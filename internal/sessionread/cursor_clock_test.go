package sessionread

import (
	"path/filepath"
	"testing"
	"time"
)

// grokBookmarkClockNano is Saturday, Dec 12, 2026, 10:00 PM (UTC+7).
const grokBookmarkClockNano int64 = 1797087600000000000

func grokBookmarkWant() time.Time {
	return time.Unix(0, grokBookmarkClockNano).UTC()
}

func grokBookmarkUserLine() string {
	return `{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Saturday, Dec 12, 2026, 10:00 PM (UTC+7)</timestamp>\n<user_query>\nPlease edit receiver.go. Do not store this query.\n</user_query>"}]}}`
}

// TestGrokClockSurvivesBookmarkAndRestart fails when BookmarkUnseen leaves
// the preceding user clock behind, or when Snapshot/Restore drop it.
func TestGrokClockSurvivesBookmarkAndRestart(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-clock", "session-grok-clock.jsonl")
	firstWrite := grokAssistant("", "StrReplace", map[string]any{"path": "history.go", "old_string": "before", "new_string": "after"})
	writeFile(t, path, grokLines(grokBookmarkUserLine(), firstWrite))

	var tail Tail
	if err := tail.BookmarkUnseen(home, nil); err != nil {
		t.Fatal(err)
	}

	appendJSONL(t, path, grokAssistant("", "StrReplace", map[string]any{"path": "after-bookmark.go", "old_string": "before", "new_string": "after"}))
	got, err := tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGrokWriteClock(t, got, "after-bookmark.go", "B2: write after bookmark")

	snap := tail.Snapshot()
	var restarted Tail
	restarted.Restore(snap)
	appendJSONL(t, path, grokAssistant("", "StrReplace", map[string]any{"path": "after-restart.go", "old_string": "before", "new_string": "after"}))
	got, err = restarted.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGrokWriteClock(t, got, "after-restart.go", "B2: write after Snapshot and Restore")
}

func assertGrokWriteClock(t *testing.T, got []Write, path, gap string) {
	t.Helper()
	if len(got) != 1 || got[0].Path != path {
		t.Fatalf("%s: Poll %+v, want one write of %s", gap, got, path)
	}
	want := grokBookmarkWant()
	if got[0].Written == nil || got[0].Written.UnixNano() == 0 {
		t.Fatalf("%s: next write carried timestamp 0, want preceding user timestamp %d", gap, grokBookmarkClockNano)
	}
	if !got[0].Written.Equal(want) {
		t.Fatalf("%s: next write carried %s (%d), want preceding user timestamp %d", gap, got[0].Written.UTC().Format(time.RFC3339Nano), got[0].Written.UnixNano(), grokBookmarkClockNano)
	}
}
