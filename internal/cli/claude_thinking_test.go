package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

const (
	claudeThinkSession   = "session-claude-think-a"
	claudeThinkFirst     = "first claude thinking block"
	claudeThinkEmpty     = ""
	claudeThinkSecond    = "second claude thinking block"
	claudeThinkHistA     = "historical claude thinking block a"
	claudeThinkHistB     = "historical claude thinking block b"
	claudeThinkLive      = "live claude thinking block after bookmark"
	claudeThinkWritePath = "claude-think-write.go"
	claudeThinkSignature = "claude-thinking-signature-must-not-be-stored"
	claudeThinkPrompt    = "CLAUDE_THINK_PROMPT_MUST_NOT_BE_STORED"
	claudeThinkAssistant = "CLAUDE_THINK_ASSISTANT_TEXT_MUST_NOT_BE_STORED"
	claudeThinkToolOut   = "CLAUDE_THINK_TOOL_OUTPUT_MUST_NOT_BE_STORED"
	claudeThinkSecret    = "sk-ClaudeThinkFakeToken0123456789abcd"
	claudeThinkCap       = 16 << 10
)

func TestClaudeThinkingStoresNonEmptyBlocksInOrder(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	_, done := startServeArgs(t, "--db", dbPath)
	plantClaudeThinkingTranscript(t, home, claudeThinkSession, claudeThinkingTranscript(
		claudeThinkSession,
		claudeThinkFirst,
		claudeThinkEmpty,
		claudeThinkSecond,
	))
	rows := waitForReasoning(t, dbPath, 2)
	waitForPathWrite(t, dbPath, claudeThinkWritePath)
	stopServe(t, done)

	if len(rows) != 2 {
		t.Fatalf("sdf.session.reasoning rows %d, want 2 (empty thinking skipped): %+v", len(rows), rows)
	}
	if got := reasoningText(rows[0]); got != claudeThinkFirst {
		t.Fatalf("first reasoning %q, want %q", got, claudeThinkFirst)
	}
	if got := reasoningText(rows[1]); got != claudeThinkSecond {
		t.Fatalf("second reasoning %q, want %q", got, claudeThinkSecond)
	}
	if got := reasoningOrder(rows[0]); got != 0 {
		t.Fatalf("first order %d, want 0", got)
	}
	if got := reasoningOrder(rows[1]); got != 1 {
		t.Fatalf("second order %d, want 1", got)
	}
	for _, row := range rows {
		assertClaudeThinkingRow(t, row, claudeThinkSession)
	}
	if !pathWriteHas(t, dbPath, claudeThinkWritePath) {
		t.Fatal("Claude Code tool write in the same transcript stored no path_writes row")
	}
	assertClaudeThinkingStoreOmitsOtherContent(t, dbPath)
}

func TestClaudeThinkingRereadStoresNoNewRows(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	_, done := startServeArgs(t, "--db", dbPath)
	plantClaudeThinkingTranscript(t, home, claudeThinkSession, claudeThinkingTranscript(
		claudeThinkSession,
		claudeThinkFirst,
		claudeThinkEmpty,
		claudeThinkSecond,
	))
	first := waitForReasoning(t, dbPath, 2)
	time.Sleep(2500 * time.Millisecond)
	again := loadReasoning(t, dbPath)
	stopServe(t, done)
	if len(again) != len(first) {
		t.Fatalf("second poll stored %d rows, want %d", len(again), len(first))
	}

	_, done = startServeArgs(t, "--db", dbPath)
	time.Sleep(500 * time.Millisecond)
	restarted := loadReasoning(t, dbPath)
	stopServe(t, done)
	if len(restarted) != 2 {
		t.Fatalf("reader restart stored %d rows, want 2", len(restarted))
	}
}

func TestClaudeThinkingIsCappedOnUTF8BoundaryAndSecretRedacted(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	_, done := startServeArgs(t, "--db", dbPath)
	redactedPrefix := "<REDACTED> "
	long := claudeThinkSecret + " " + strings.Repeat("a", claudeThinkCap-1-len(redactedPrefix)) + "€TAIL"
	plantClaudeThinkingTranscript(t, home, claudeThinkSession, claudeThinkingLine(
		claudeThinkSession, "2026-12-12T14:59:00Z", long, claudeThinkSignature,
	)+"\n")
	rows := waitForReasoning(t, dbPath, 1)
	stopServe(t, done)
	if len(rows) != 1 {
		t.Fatalf("rows %d, want 1", len(rows))
	}
	got := reasoningText(rows[0])
	if len(got) > claudeThinkCap {
		t.Fatalf("stored thinking %d bytes, want at most %d", len(got), claudeThinkCap)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("stored thinking is not valid UTF-8 (%d bytes)", len(got))
	}
	if strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("stored thinking contains U+FFFD (%d bytes)", len(got))
	}
	if strings.Contains(got, "€") || strings.Contains(got, "TAIL") {
		t.Fatalf("cap kept bytes past the UTF-8 boundary: last bytes %q", got[max(0, len(got)-8):])
	}
	if strings.Contains(got, claudeThinkSecret) {
		t.Fatal("secret-shaped token was stored in thinking")
	}
	if !strings.Contains(got, "<REDACTED>") {
		t.Fatal("thinking did not store the secret-shaped token as <REDACTED>")
	}
	assertClaudeThinkingRow(t, rows[0], claudeThinkSession)
}

func TestClaudeThinkingDoesNotStoreSignature(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	_, done := startServeArgs(t, "--db", dbPath)
	plantClaudeThinkingTranscript(t, home, claudeThinkSession, claudeThinkingLine(
		claudeThinkSession, "2026-12-12T14:59:00Z", claudeThinkFirst, claudeThinkSignature,
	)+"\n")
	rows := waitForReasoning(t, dbPath, 1)
	stopServe(t, done)
	if len(rows) != 1 {
		t.Fatalf("rows %d, want 1", len(rows))
	}
	if reasoningText(rows[0]) != claudeThinkFirst {
		t.Fatalf("reasoning %q, want %q", reasoningText(rows[0]), claudeThinkFirst)
	}
	blob := storeBlob(t, dbPath)
	if strings.Contains(blob, claudeThinkSignature) {
		t.Fatal("stored row contains the thinking signature")
	}
	if rows[0].Attributes != nil {
		if _, ok := rows[0].Attributes["signature"]; ok {
			t.Fatal("stored row has a signature attribute")
		}
	}
}

func TestClaudeThinkingLiveBookmarkStoresOnlyAppendedBlock(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	path := plantClaudeThinkingTranscript(t, home, claudeThinkSession, claudeThinkingTranscript(
		claudeThinkSession,
		claudeThinkHistA,
		claudeThinkEmpty,
		claudeThinkHistB,
	))

	_, done := startServeArgs(t, "--db", dbPath)
	waitForClaudeJSONLBookmark(t, dbPath, path)
	if rows := loadReasoning(t, dbPath); len(rows) != 0 {
		stopServe(t, done)
		t.Fatalf("startup stored %d historical Claude thinking rows, want 0: %+v", len(rows), rows)
	}
	if pathWriteHas(t, dbPath, claudeThinkWritePath) {
		stopServe(t, done)
		t.Fatal("startup stored the historical Claude path write")
	}

	appendClaudeThinking(t, path, claudeThinkSession, claudeThinkLive, claudeThinkSignature)
	rows := waitForReasoning(t, dbPath, 1)
	stopServe(t, done)

	if len(rows) != 1 || reasoningText(rows[0]) != claudeThinkLive {
		t.Fatalf("append poll reasoning %+v, want only %q", rows, claudeThinkLive)
	}
	if reasoningText(rows[0]) == claudeThinkHistA || reasoningText(rows[0]) == claudeThinkHistB {
		t.Fatal("live reader stored a historical thinking block from before the bookmark")
	}
	if got := reasoningOrder(rows[0]); got != 2 {
		t.Fatalf("live thinking order %d, want 2 (the count of non-empty historical thinking blocks)", got)
	}
	assertClaudeThinkingRow(t, rows[0], claudeThinkSession)
}

func TestImportSessionsBackfillsClaudeThinkingAndIsIdempotent(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	plantClaudeThinkingTranscript(t, home, claudeThinkSession, claudeThinkingTranscript(
		claudeThinkSession,
		claudeThinkFirst,
		claudeThinkEmpty,
		claudeThinkSecond,
	))

	first := run(t, "import-sessions", "--db", dbPath)
	if first.code != 0 {
		t.Fatalf("sdf import-sessions --db PATH: %d stdout %q stderr %q", first.code, first.stdout, first.stderr)
	}
	rows := loadReasoning(t, dbPath)
	if len(rows) != 2 {
		t.Fatalf("import-sessions stored %d Claude thinking rows, want 2: %+v", len(rows), rows)
	}
	if reasoningText(rows[0]) != claudeThinkFirst || reasoningText(rows[1]) != claudeThinkSecond {
		t.Fatalf("import-sessions order %+v %+v", reasoningText(rows[0]), reasoningText(rows[1]))
	}
	if rows[0].SessionID == nil || *rows[0].SessionID != claudeThinkSession {
		t.Fatalf("session.id %v, want %s", rows[0].SessionID, claudeThinkSession)
	}
	if !pathWriteHas(t, dbPath, claudeThinkWritePath) {
		t.Fatal("import-sessions stored no Claude path_writes row from the same transcript")
	}
	reasonN := len(rows)
	writes := pathWriteCount(t, dbPath)

	second := run(t, "import-sessions", "--db", dbPath)
	if second.code != 0 {
		t.Fatalf("second sdf import-sessions: %d stdout %q stderr %q", second.code, second.stdout, second.stderr)
	}
	if got := loadReasoning(t, dbPath); len(got) != reasonN {
		t.Fatalf("second import-sessions stored %d reasoning rows, want %d", len(got), reasonN)
	}
	if pathWriteCount(t, dbPath) != writes {
		t.Fatalf("second import-sessions stored extra path_writes: %d then %d", writes, pathWriteCount(t, dbPath))
	}
}

func TestClaudeThinkingSkipsUnparsedLineAndKeepsServeRunning(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	base, logs, stop := startServeProc(t, home, dbPath)
	defer stop()
	body := "this line is not json\n" + claudeThinkingTranscript(
		claudeThinkSession,
		claudeThinkFirst,
		"   \t\n",
		claudeThinkSecond,
	)
	plantClaudeThinkingTranscript(t, home, claudeThinkSession, body)
	rows := waitForReasoning(t, dbPath, 2)
	if got := getFresh(t, base+"/health"); got != 200 {
		t.Fatalf("health %d after an unparsed Claude Code line:\n%s", got, logs.String())
	}
	if len(rows) != 2 {
		t.Fatalf("rows %d, want 2 after skipping the unparsed line and whitespace thinking: %+v", len(rows), rows)
	}
	if reasoningText(rows[0]) != claudeThinkFirst || reasoningText(rows[1]) != claudeThinkSecond {
		t.Fatalf("stored %+v %+v", reasoningText(rows[0]), reasoningText(rows[1]))
	}
}

func TestClaudeThinkingSessionIDFallsBackToBasename(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	_, done := startServeArgs(t, "--db", dbPath)
	path := filepath.Join(home, ".claude", "projects", "-tmp-proj", "session-claude-think-file.jsonl")
	writeCursorFile(t, path, claudeThinkingLine("", "2026-12-12T14:59:00Z", claudeThinkFirst, claudeThinkSignature)+"\n")
	rows := waitForReasoning(t, dbPath, 1)
	stopServe(t, done)
	if len(rows) != 1 {
		t.Fatalf("rows %d, want 1", len(rows))
	}
	if rows[0].SessionID == nil || *rows[0].SessionID != "session-claude-think-file" {
		t.Fatalf("session.id %v, want session-claude-think-file", rows[0].SessionID)
	}
}

func TestClaudeThinkingKeepsSelectiveStorageDrops(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	base, done := startSelectiveServe(t, dbPath)
	plantClaudeThinkingTranscript(t, home, claudeThinkSession, claudeThinkingLine(
		claudeThinkSession, "2026-12-12T14:59:00Z", claudeThinkFirst, claudeThinkSignature,
	)+"\n")
	waitForReasoning(t, dbPath, 1)
	body := grokLogsJSON([]map[string]any{
		{"name": "grok_code.user_prompt", "attrs": map[string]any{
			"session.id": claudeThinkSession, "event.name": "grok_code.user_prompt",
			"prompt": reasonPrompt, "user_prompt": reasonPrompt,
		}},
		{"name": "grok_code.tool_result", "attrs": map[string]any{
			"session.id": claudeThinkSession, "event.name": "grok_code.tool_result",
			"tool_name": "read_file", "tool_use_id": "call-read-claude-think", "success": true, "outcome": "success",
			"tool_output": reasonReadOut,
		}},
	})
	post := postOTLP(t, base+"/v1/logs", "", body)
	if post.statusCode != 200 {
		t.Fatalf("POST logs: %d %s", post.statusCode, post.body)
	}
	stopServe(t, done)

	blob := storeBlob(t, dbPath)
	if !strings.Contains(blob, claudeThinkFirst) {
		t.Fatal("Claude thinking text was dropped")
	}
	if strings.Contains(blob, reasonReadOut) {
		t.Fatal("selective storage kept read_file output on a session that also stored Claude thinking")
	}
}

func TestClaudeThinkingDocsNameConfirmedShape(t *testing.T) {
	root := moduleRoot(t)
	files := []string{
		filepath.Join(root, "docs", "receiver.md"),
		filepath.Join(root, "docs", "agents.md"),
		filepath.Join(root, "docs", "summary.md"),
		filepath.Join(root, "CHANGELOG.md"),
	}
	for _, path := range files {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		if path == filepath.Join(root, "CHANGELOG.md") {
			text = unreleasedChangelog(t, text)
		}
		lower := strings.ToLower(text)
		if strings.Contains(lower, "shape was not confirmed") {
			t.Errorf("%s still says the Claude Code thinking shape was not confirmed", path)
		}
		if strings.Contains(lower, "thinking") && strings.Contains(lower, "follow-up") && strings.Contains(lower, "claude") {
			t.Errorf("%s still describes Claude Code thinking as a follow-up", path)
		}
		if !strings.Contains(lower, "claude") || !strings.Contains(lower, "thinking") {
			t.Errorf("%s does not say Claude Code thinking is stored", path)
			continue
		}
		if !claudeThinkingStored(lower) {
			t.Errorf("%s does not say Claude Code thinking is stored", path)
		}
		if !namesClaudeThinkingShape(text) {
			t.Errorf("%s does not name the confirmed thinking block shape (type, thinking, signature)", path)
		}
	}
}

func claudeThinkingStored(lower string) bool {
	return strings.Contains(lower, "thinking") && (strings.Contains(lower, "stored") || strings.Contains(lower, "stores") || strings.Contains(lower, "store"))
}

func namesClaudeThinkingShape(text string) bool {
	lower := strings.ToLower(text)
	hasType := strings.Contains(lower, "type")
	hasThinking := strings.Contains(text, "`thinking`") || strings.Contains(lower, "thinking")
	hasSignature := strings.Contains(text, "`signature`") || strings.Contains(lower, "signature")
	return hasType && hasThinking && hasSignature
}

func unreleasedChangelog(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, "## [Unreleased]")
	if start < 0 {
		t.Fatal("CHANGELOG.md has no [Unreleased] section")
	}
	rest := body[start+len("## [Unreleased]"):]
	if next := strings.Index(rest, "\n## ["); next >= 0 {
		rest = rest[:next]
	}
	return rest
}

func plantClaudeThinkingTranscript(t *testing.T, home, session, body string) string {
	t.Helper()
	path := filepath.Join(home, ".claude", "projects", "-tmp-proj", session+".jsonl")
	writeCursorFile(t, path, body)
	return path
}

func claudeThinkingTranscript(session, first, empty, second string) string {
	return strings.Join([]string{
		claudeUserLine(session, claudeThinkPrompt),
		claudeThinkingLine(session, "2026-12-12T14:59:00Z", first, claudeThinkSignature),
		claudeThinkingLine(session, "2026-12-12T14:59:01Z", empty, claudeThinkSignature),
		claudeThinkingLine(session, "2026-12-12T14:59:02Z", second, claudeThinkSignature),
		claudeWriteLine(session, "2026-12-12T14:59:03Z", claudeThinkWritePath),
		claudeToolResultLine(session, claudeThinkToolOut),
	}, "\n") + "\n"
}

func claudeThinkingLine(session, ts, thinking, signature string) string {
	rec := map[string]any{
		"type":      "assistant",
		"timestamp": ts,
		"message": map[string]any{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": thinking, "signature": signature},
				map[string]any{"type": "text", "text": claudeThinkAssistant},
			},
		},
	}
	if session != "" {
		rec["sessionId"] = session
	}
	return mustJSONCLI(rec)
}

func claudeUserLine(session, prompt string) string {
	return mustJSONCLI(map[string]any{
		"type":      "user",
		"sessionId": session,
		"timestamp": "2026-12-12T14:58:00Z",
		"message":   map[string]any{"role": "user", "content": prompt},
	})
}

func claudeWriteLine(session, ts, path string) string {
	return mustJSONCLI(map[string]any{
		"type":      "assistant",
		"sessionId": session,
		"timestamp": ts,
		"message": map[string]any{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "text", "text": claudeThinkAssistant},
				map[string]any{"type": "tool_use", "name": "Write", "input": map[string]any{"file_path": path, "content": claudeThinkAssistant}},
			},
		},
	})
}

func claudeToolResultLine(session, output string) string {
	return mustJSONCLI(map[string]any{
		"type":      "user",
		"sessionId": session,
		"timestamp": "2026-12-12T14:59:04Z",
		"message": map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "tool_result", "content": output},
			},
		},
	})
}

func appendClaudeThinking(t *testing.T, path, session, thinking, signature string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(claudeThinkingLine(session, "2026-12-12T15:00:00Z", thinking, signature) + "\n"); err != nil {
		t.Fatal(err)
	}
}

func waitForClaudeJSONLBookmark(t *testing.T, dbPath, filePath string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if n := pathWriteCount(t, dbPath); n != 0 {
			t.Fatalf("startup stored %d historical path_writes, want 0", n)
		}
		if rows := loadReasoning(t, dbPath); len(rows) != 0 {
			t.Fatalf("startup stored %d historical sdf.session.reasoning rows, want 0: %+v", len(rows), rows)
		}
		if sessionCursorCount(t, dbPath) >= 1 {
			assertJSONLCursorAtEnd(t, dbPath, filePath)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for Claude jsonl bookmark, cursors %d", sessionCursorCount(t, dbPath))
}

func assertClaudeThinkingRow(t *testing.T, row record.Record, session string) {
	t.Helper()
	if row.SessionID == nil || *row.SessionID != session {
		t.Fatalf("session.id %v, want %s", row.SessionID, session)
	}
	if row.Name == nil || *row.Name != "sdf.session.reasoning" {
		t.Fatalf("name %v", row.Name)
	}
	if row.Signal != "logs" {
		t.Fatalf("signal %q, want logs", row.Signal)
	}
	if row.DedupKey == nil || *row.DedupKey == "" {
		t.Fatalf("missing dedup_key: %+v", row)
	}
	if strings.Contains(reasoningText(row), claudeThinkAssistant) {
		t.Fatalf("stored assistant text: %+v", row)
	}
}

func assertClaudeThinkingStoreOmitsOtherContent(t *testing.T, dbPath string) {
	t.Helper()
	blob := storeBlob(t, dbPath)
	for _, banned := range []string{claudeThinkPrompt, claudeThinkAssistant, claudeThinkToolOut, claudeThinkSignature} {
		if strings.Contains(blob, banned) {
			t.Fatalf("store kept transcript text %q", banned)
		}
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.PathWrites()
	if err != nil {
		t.Fatal(err)
	}
	pathBlob := pathWriteBlob(rows)
	for _, banned := range []string{claudeThinkPrompt, claudeThinkAssistant, claudeThinkToolOut, claudeThinkFirst, claudeThinkSecond} {
		if strings.Contains(pathBlob, banned) {
			t.Fatalf("path_writes kept transcript text %q", banned)
		}
	}
}

func reasoningOrder(row record.Record) int {
	if row.Attributes == nil {
		return -1
	}
	switch v := row.Attributes["order"].(type) {
	case float64:
		return int(v)
	case int64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return -1
		}
		return int(n)
	default:
		return -1
	}
}

func mustJSONCLI(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
