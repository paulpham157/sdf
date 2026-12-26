package cli_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

const (
	storedTextSession = "session-stored-text-578"
	plainToolSession  = "session-plain-tool-578"
	leftoverSession   = "session-leftover-text-578"

	storedReadPath  = "/tmp/sdf-578/notes.txt"
	storedEditPath  = "/tmp/sdf-578/src/main.go"
	storedPassCmd   = "echo SDF578_PASS_CMD"
	storedFailCmd   = "echo SDF578_FAIL_CMD; exit 7"
	storedFailTail  = "SDF578_FAIL_TAIL permission denied"
	storedPassOut   = "SDF578_PASS_OUT must stay hidden"
	storedReadOut   = "SDF578_READ_OUT notes.txt body must stay hidden"
	storedEditOld   = "SDF578_EDIT_OLD payload must stay hidden"
	storedEditNew   = "SDF578_EDIT_NEW payload must stay hidden"
	storedReasonOne = "SDF578_REASON_ONE first stored block"
	storedReasonTwo = "SDF578_REASON_TWO second stored block"
	plainToolLine   = "    - bash call_id=plain-1 success=true duration_ms=12 source=logs grok_code.tool_result"

	storedReadID = "call-read-578"
	storedEditID = "call-edit-578"
	storedPassID = "call-pass-578"
	storedFailID = "call-fail-578"
	plainToolID  = "plain-1"
	leftoverID   = "call-leftover-578"
)

func TestSummaryPrintsStoredFilePathAndFullCommand(t *testing.T) {
	dbPath := seedStoredTextStore(t)
	out := run(t, "summary", "--db", dbPath, "--session", storedTextSession)
	if out.code != 0 {
		t.Fatalf("sdf summary: %d %s", out.code, out.stderr)
	}
	section := toolCallsSection(t, out.stdout)
	readCall := callBlock(t, section, storedReadID)
	if !strings.Contains(readCall, storedReadPath) {
		t.Fatalf("read call omitted stored file_path %q:\n%s", storedReadPath, readCall)
	}
	editCall := callBlock(t, section, storedEditID)
	if !strings.Contains(editCall, storedEditPath) {
		t.Fatalf("edit call omitted stored file_path %q:\n%s", storedEditPath, editCall)
	}
	passCall := callBlock(t, section, storedPassID)
	if !strings.Contains(passCall, storedPassCmd) {
		t.Fatalf("passing call omitted stored full_command %q:\n%s", storedPassCmd, passCall)
	}
	failCall := callBlock(t, section, storedFailID)
	if !strings.Contains(failCall, storedFailCmd) {
		t.Fatalf("failed call omitted stored full_command %q:\n%s", storedFailCmd, failCall)
	}
}

func TestSummaryPrintsFailedToolOutputAndHidesSuccessfulOutput(t *testing.T) {
	dbPath := seedStoredTextStore(t)
	out := run(t, "summary", "--db", dbPath, "--session", storedTextSession)
	if out.code != 0 {
		t.Fatalf("sdf summary: %d %s", out.code, out.stderr)
	}
	section := toolCallsSection(t, out.stdout)
	failCall := callBlock(t, section, storedFailID)
	if !strings.Contains(failCall, storedFailTail) {
		t.Fatalf("failed call omitted stored tool_output tail %q:\n%s", storedFailTail, failCall)
	}
	if strings.Contains(out.stdout, storedPassOut) {
		t.Fatalf("summary printed a successful call's output:\n%s", out.stdout)
	}
	if strings.Contains(out.stdout, storedReadOut) {
		t.Fatalf("summary printed read_file output:\n%s", out.stdout)
	}
}

func TestSummaryPrintsStoredReasoningInOrder(t *testing.T) {
	dbPath := seedStoredTextStore(t)
	out := run(t, "summary", "--db", dbPath, "--session", storedTextSession)
	if out.code != 0 {
		t.Fatalf("sdf summary: %d %s", out.code, out.stderr)
	}
	first := strings.Index(out.stdout, storedReasonOne)
	second := strings.Index(out.stdout, storedReasonTwo)
	if first < 0 || second < 0 {
		t.Fatalf("summary omitted stored reasoning text:\n%s", out.stdout)
	}
	if first > second {
		t.Fatalf("reasoning printed out of stored order:\n%s", out.stdout)
	}
}

func TestSummaryJSONIncludesStoredToolFieldsAndReasoning(t *testing.T) {
	dbPath := seedStoredTextStore(t)
	out := run(t, "summary", "--db", dbPath, "--session", storedTextSession, "--json")
	if out.code != 0 {
		t.Fatalf("sdf summary --json: %d %s", out.code, out.stderr)
	}
	readCall := jsonToolCall(t, out.stdout, storedTextSession, storedReadID)
	if !strings.Contains(readCall, storedReadPath) {
		t.Fatalf("JSON read call omitted file_path: %s", readCall)
	}
	passCall := jsonToolCall(t, out.stdout, storedTextSession, storedPassID)
	if !strings.Contains(passCall, storedPassCmd) {
		t.Fatalf("JSON passing call omitted full_command: %s", passCall)
	}
	failCall := jsonToolCall(t, out.stdout, storedTextSession, storedFailID)
	if !strings.Contains(failCall, storedFailCmd) || !strings.Contains(failCall, storedFailTail) {
		t.Fatalf("JSON failed call omitted command or tool_output: %s", failCall)
	}
	first := strings.Index(out.stdout, storedReasonOne)
	second := strings.Index(out.stdout, storedReasonTwo)
	if first < 0 || second < 0 {
		t.Fatalf("JSON omitted stored reasoning: %s", out.stdout)
	}
	if first > second {
		t.Fatalf("JSON reasoning out of stored order: %s", out.stdout)
	}
	if strings.Contains(out.stdout, storedPassOut) || strings.Contains(out.stdout, storedReadOut) || strings.Contains(out.stdout, storedEditOld) || strings.Contains(out.stdout, storedEditNew) {
		t.Fatalf("JSON printed dropped tool content: %s", out.stdout)
	}
}

func TestSummaryKeepsMetadataOnlyToolLineAndInventsNoText(t *testing.T) {
	dbPath := seedPlainToolStore(t)
	text := run(t, "summary", "--db", dbPath, "--session", plainToolSession)
	if text.code != 0 {
		t.Fatalf("sdf summary: %d %s", text.code, text.stderr)
	}
	section := toolCallsSection(t, text.stdout)
	if !strings.Contains(section, plainToolLine) {
		t.Fatalf("metadata-only call lost today's line %q:\n%s", plainToolLine, section)
	}
	for _, invented := range []string{storedReadPath, storedPassCmd, storedFailTail, storedReasonOne, storedPassOut, storedEditOld} {
		if strings.Contains(text.stdout, invented) {
			t.Fatalf("plain session invented %q:\n%s", invented, text.stdout)
		}
	}
	asJSON := run(t, "summary", "--db", dbPath, "--session", plainToolSession, "--json")
	if asJSON.code != 0 {
		t.Fatalf("sdf summary --json: %d %s", asJSON.code, asJSON.stderr)
	}
	assertEmptyReasoningAgrees(t, text.stdout, asJSON.stdout)
	call := jsonToolCall(t, asJSON.stdout, plainToolSession, plainToolID)
	for _, invented := range []string{storedReadPath, storedPassCmd, storedFailTail, storedReasonOne} {
		if strings.Contains(call, invented) {
			t.Fatalf("plain JSON call invented %q: %s", invented, call)
		}
	}
}

func TestSummaryOmitsDroppedContentLeftInAnOlderStore(t *testing.T) {
	dbPath := seedLeftoverContentStore(t)
	blob := storeFileBlob(t, dbPath)
	for _, kept := range []string{storedPassOut, storedEditOld, storedEditNew} {
		if !strings.Contains(blob, kept) {
			t.Fatalf("leftover store lost %q before summary", kept)
		}
	}
	text := run(t, "summary", "--db", dbPath, "--session", leftoverSession)
	if text.code != 0 {
		t.Fatalf("sdf summary: %d %s", text.code, text.stderr)
	}
	asJSON := run(t, "summary", "--db", dbPath, "--session", leftoverSession, "--json")
	if asJSON.code != 0 {
		t.Fatalf("sdf summary --json: %d %s", asJSON.code, asJSON.stderr)
	}
	for _, body := range []string{text.stdout, asJSON.stdout} {
		for _, dropped := range []string{storedPassOut, storedEditOld, storedEditNew, storedReadOut} {
			if strings.Contains(body, dropped) {
				t.Fatalf("summary printed dropped content %q:\n%s", dropped, body)
			}
		}
	}
}

func TestSummaryDocsNameStoredTextOnSummaryAndSessionPage(t *testing.T) {
	summaryDoc := readRepoFile(t, "docs/summary.md")
	changelog := storedTextUnreleasedChangelog(t, readRepoFile(t, "CHANGELOG.md"))
	for _, doc := range []struct {
		name string
		body string
	}{
		{"docs/summary.md", summaryDoc},
		{"CHANGELOG.md [Unreleased]", changelog},
	} {
		lower := strings.ToLower(doc.body)
		for _, need := range []string{"file_path", "full_command", "tool_output"} {
			if !strings.Contains(lower, need) {
				t.Errorf("%s does not say the summary and session page show stored %s", doc.name, need)
			}
		}
		if !strings.Contains(lower, "session page") {
			t.Errorf("%s does not say the session page shows the stored text", doc.name)
		}
		if !strings.Contains(lower, "sdf summary") && !strings.Contains(lower, "summary") {
			t.Errorf("%s does not say sdf summary shows the stored text", doc.name)
		}
		if !strings.Contains(lower, "reasoning") {
			t.Errorf("%s does not say the summary and session page show stored reasoning", doc.name)
		}
	}
	summaryLower := strings.ToLower(summaryDoc)
	if !strings.Contains(summaryLower, "reasoning text") && !strings.Contains(summaryLower, "stored reasoning") {
		t.Error("docs/summary.md does not say sdf summary and the session page show stored reasoning text")
	}
}

func seedStoredTextStore(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	session := storedTextSession
	rows := []record.Record{
		grokToolResult(session, 1_000, map[string]any{
			"tool_name": "read_file", "tool_use_id": storedReadID, "success": true, "duration_ms": 8,
			"tool_parameters": map[string]any{"file_path": storedReadPath},
			"tool_output":     storedReadOut,
		}),
		grokToolResult(session, 2_000, map[string]any{
			"tool_name": "search_replace", "tool_use_id": storedEditID, "success": true, "duration_ms": 9,
			"tool_parameters": map[string]any{
				"file_path": storedEditPath, "old_string": storedEditOld, "new_string": storedEditNew, "content": storedEditNew,
			},
		}),
		grokToolResult(session, 3_000, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": storedPassID, "success": true, "duration_ms": 11,
			"full_command": storedPassCmd, "tool_output": storedPassOut,
		}),
		grokToolResult(session, 4_000, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": storedFailID, "success": false, "duration_ms": 13,
			"exit_code": 7, "full_command": storedFailCmd, "tool_output": storedFailTail,
		}),
		reasoningRow(session, 5_000, 0, storedReasonOne),
		reasoningRow(session, 6_000, 1, storedReasonTwo),
	}
	if _, err := db.Insert(rows); err != nil {
		t.Fatal(err)
	}
	stored, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	blob := ""
	for _, row := range stored {
		encoded, err := json.Marshal(row.Attributes)
		if err != nil {
			t.Fatal(err)
		}
		blob += string(encoded)
	}
	for _, kept := range []string{storedReadPath, storedEditPath, storedPassCmd, storedFailCmd, storedFailTail, storedReasonOne, storedReasonTwo} {
		if !strings.Contains(blob, kept) {
			t.Fatalf("store dropped kept text %q", kept)
		}
	}
	for _, dropped := range []string{storedPassOut, storedReadOut, storedEditOld, storedEditNew} {
		if strings.Contains(blob, dropped) {
			t.Fatalf("store kept dropped text %q", dropped)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func seedPlainToolStore(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	session := plainToolSession
	if _, err := db.Insert([]record.Record{
		grokToolResult(session, 1_000, map[string]any{
			"tool_name": "bash", "tool_use_id": plainToolID, "success": true, "duration_ms": 12,
		}),
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func seedLeftoverContentStore(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	attrs := map[string]any{
		"session.id":   leftoverSession,
		"event.name":   "grok_code.tool_result",
		"tool_name":    "search_replace",
		"tool_use_id":  leftoverID,
		"success":      true,
		"duration_ms":  4,
		"file_path":    storedEditPath,
		"full_command": storedPassCmd,
		"tool_output":  storedPassOut,
		"old_string":   storedEditOld,
		"new_string":   storedEditNew,
		"content":      storedEditNew,
		"sdf.content":  "kept",
	}
	body, err := json.Marshal(attrs)
	if err != nil {
		t.Fatal(err)
	}
	resource, _ := json.Marshal(map[string]any{"service.name": "grok-cli"})
	if _, err := raw.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, time_unix_nano, attributes_json, resource_json, body)
		VALUES ('2026-12-26T00:00:00Z', 'logs', 'grok-cli', ?, 'grok_code.tool_result', 1000, ?, ?, 'grok_code.tool_result')`,
		leftoverSession, string(body), string(resource)); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func grokToolResult(session string, when int64, attrs map[string]any) record.Record {
	all := map[string]any{"session.id": session, "event.name": "grok_code.tool_result"}
	for k, v := range attrs {
		all[k] = v
	}
	name := "grok_code.tool_result"
	return record.Record{
		Signal:       "logs",
		ServiceName:  record.Str("grok-cli"),
		SessionID:    record.Str(session),
		Name:         record.Str(name),
		Body:         record.Str(name),
		TimeUnixNano: record.Int64(when),
		Attributes:   all,
		Resource:     map[string]any{"service.name": "grok-cli"},
	}
}

func reasoningRow(session string, when, order int64, text string) record.Record {
	name := "sdf.session.reasoning"
	return record.Record{
		Signal:       "logs",
		SessionID:    record.Str(session),
		Name:         record.Str(name),
		TimeUnixNano: record.Int64(when),
		Attributes: map[string]any{
			"session.id": session,
			"event.name": name,
			"reasoning":  text,
			"order":      order,
		},
		Resource: map[string]any{},
	}
}

func toolCallsSection(t *testing.T, text string) string {
	t.Helper()
	start := strings.Index(text, "  tool_calls:\n")
	if start < 0 {
		t.Fatalf("no tool_calls section:\n%s", text)
	}
	rest := text[start+len("  tool_calls:\n"):]
	end := len(rest)
	for _, marker := range []string{"\n  missing:", "\n  outcome:", "\n  reasoning:", "\nunattributed:", "\nmerged_session_cost_usd:", "\ncpao_usd:", "\nbudget:", "\nwarning:"} {
		if i := strings.Index(rest, marker); i >= 0 && i < end {
			end = i
		}
	}
	return rest[:end]
}

func callBlock(t *testing.T, section, callID string) string {
	t.Helper()
	needle := "call_id=" + callID
	start := strings.Index(section, needle)
	if start < 0 {
		t.Fatalf("tool_calls omitted %s:\n%s", needle, section)
	}
	lineStart := strings.LastIndex(section[:start], "\n")
	if lineStart < 0 {
		lineStart = 0
	} else {
		lineStart++
	}
	rest := section[start+len(needle):]
	next := strings.Index(rest, "\n    - ")
	if next < 0 {
		return section[lineStart:]
	}
	return section[lineStart : start+len(needle)+next]
}

func jsonToolCall(t *testing.T, body, sessionID, callID string) string {
	t.Helper()
	var report map[string]any
	if err := json.Unmarshal([]byte(body), &report); err != nil {
		t.Fatalf("json: %v\n%s", err, body)
	}
	sessions, _ := report["sessions"].([]any)
	foundSession := false
	for _, item := range sessions {
		session, _ := item.(map[string]any)
		if session["session_id"] != sessionID {
			continue
		}
		foundSession = true
		calls, _ := session["tool_calls"].([]any)
		for _, raw := range calls {
			call, _ := raw.(map[string]any)
			if call["call_id"] == callID {
				encoded, err := json.Marshal(call)
				if err != nil {
					t.Fatal(err)
				}
				return string(encoded)
			}
		}
	}
	if !foundSession {
		t.Fatalf("json omitted session %s:\n%s", sessionID, body)
	}
	t.Fatalf("json omitted tool call %s for session %s:\n%s", callID, sessionID, body)
	return ""
}

func assertEmptyReasoningAgrees(t *testing.T, text, jsonBody string) {
	t.Helper()
	textHasSection := strings.Contains(text, "\n  reasoning:")
	var report map[string]any
	if err := json.Unmarshal([]byte(jsonBody), &report); err != nil {
		t.Fatal(err)
	}
	sessions, _ := report["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("json sessions %d", len(sessions))
	}
	session, _ := sessions[0].(map[string]any)
	_, jsonHas := session["reasoning"]
	if textHasSection != jsonHas {
		t.Fatalf("empty reasoning disagrees: text section=%v json field=%v\ntext:\n%s\njson:\n%s", textHasSection, jsonHas, text, jsonBody)
	}
	if jsonHas {
		switch v := session["reasoning"].(type) {
		case nil:
		case []any:
			if len(v) != 0 {
				t.Fatalf("plain session JSON invented reasoning: %#v", v)
			}
		case string:
			if strings.TrimSpace(v) != "" && v != "(none)" {
				t.Fatalf("plain session JSON invented reasoning: %q", v)
			}
		default:
			t.Fatalf("plain session JSON reasoning %#v", v)
		}
	}
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			body, err := os.ReadFile(filepath.Join(dir, rel))
			if err != nil {
				t.Fatal(err)
			}
			return string(body)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found from %s", dir)
		}
		dir = parent
	}
}

func storeFileBlob(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func storedTextUnreleasedChangelog(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, "## [Unreleased]")
	if start < 0 {
		t.Fatal("CHANGELOG.md has no [Unreleased] section")
	}
	rest := body[start+len("## [Unreleased]"):]
	if i := strings.Index(rest, "\n## "); i >= 0 {
		return rest[:i]
	}
	return rest
}
