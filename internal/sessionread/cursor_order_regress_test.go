package sessionread

import (
	"os"
	"path/filepath"
	"testing"
)

const (
	orderReasonSession = "session-grok-reason-order"
	orderReasonHistA   = "historical reasoning block a"
	orderReasonHistB   = "historical reasoning block b"
	orderReasonLive    = "live reasoning block after bookmark"
)

// TestLiveReasoningOrderCountsHistoricalBlocks fails when a live block
// stored after a bookmark is numbered from 0 instead of the count of
// non-empty historical blocks, which would collide with a later import.
func TestLiveReasoningOrderCountsHistoricalBlocks(t *testing.T) {
	home, path := plantOrderSession(t, []string{orderReasonHistA, orderReasonHistB})

	var tail Tail
	if err := tail.BookmarkUnseen(home, nil); err != nil {
		t.Fatal(err)
	}
	hist, _, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	tail.CommitReasoning()
	if len(hist) != 0 {
		t.Fatalf("B4: bookmark stored historical blocks: %+v", hist)
	}

	appendPollReasoning(t, path, "", orderReasonLive, 2)
	live, _, err := tail.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	tail.CommitReasoning()
	if len(live) != 1 || live[0].Text != orderReasonLive {
		t.Fatalf("B4: live poll %+v, want %q", live, orderReasonLive)
	}
	if live[0].Order != 2 {
		t.Fatalf("B4: live block order %d, want 2 (the count of non-empty historical blocks), not 0", live[0].Order)
	}

	var imported Tail
	blocks, _, err := imported.PollReasoning(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	byText := map[string]Reasoning{}
	for _, b := range blocks {
		byText[b.Text] = b
	}
	histA, okA := byText[orderReasonHistA]
	histB, okB := byText[orderReasonHistB]
	importedLive, okLive := byText[orderReasonLive]
	if !okA || !okB || !okLive {
		t.Fatalf("B4: later import %+v, want both historical blocks and the live block", blocks)
	}
	if histA.Order != 0 || histB.Order != 1 {
		t.Fatalf("B4: later import historical orders %d and %d, want 0 and 1", histA.Order, histB.Order)
	}
	if importedLive.Order != 2 {
		t.Fatalf("B4: later import live block order %d, want 2 so the live row keeps order 2", importedLive.Order)
	}
	if live[0].Order == histA.Order || live[0].Order == histB.Order {
		t.Fatalf("B4: live order %d shares an order with a historical block in the same session", live[0].Order)
	}
}

func plantOrderSession(t *testing.T, texts []string) (home, path string) {
	t.Helper()
	home = t.TempDir()
	dir := filepath.Join(home, ".grok", "agent-host", "sessions", orderReasonSession)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := "{\"schemaVersion\":1,\"sessionId\":\"" + orderReasonSession + "\"}\n"
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "session.sqlite")
	db := openPollSession(t, path, "")
	for i, text := range texts {
		insertPollReasoning(t, db, text, i)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return home, path
}
