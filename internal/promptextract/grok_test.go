package promptextract

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// grok_2_0_13_agent_host_live_shape.jsonl is a sanitized copy of a live
// Grok Build 2.0.13 agent-host transcript written on this machine on
// 2026-12-07 (Asia/Singapore). The original was
// ~/.grok/agent-host/projects/workspace-transcript-2x-live-proj/agent-transcripts/<id>/<id>.jsonl,
// produced by `grok --trust --always-approve --no-memory -p` (then -r)
// against a throwaway repo. Session ids, prompt text, timestamps, and
// tool-call ids were replaced. The record shape, role values, and
// block types (text, tool_use) are unchanged. That live file had no
// tool-result or system lines; those shapes are covered by synthetic
// cases below, including a role "tool" / type "tool-result" record
// taken from the same runtime's session.sqlite (content wrapped in
// "message" to match the jsonl envelope).
func TestGrok20AgentHostLiveShapeFixture(t *testing.T) {
	body := readTestdata(t, "grok_2_0_13_agent_host_live_shape.jsonl")
	if !utf8.Valid(body) {
		t.Fatal("fixture is not UTF-8")
	}
	lines := bytes.Split(bytes.TrimSuffix(body, []byte("\n")), []byte("\n"))
	if len(lines) != 6 {
		t.Fatalf("lines %d", len(lines))
	}
	res, err := Extract(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors %v", res.Errors)
	}
	want := []Prompt{
		{Line: 1, Timestamp: "Monday, Dec 7, 2026, 12:00 AM (UTC+0)", Text: "In ra chữ hello."},
		{Line: 4, Timestamp: "Monday, Dec 7, 2026, 12:01 AM (UTC+0)", Text: "In ra chữ chào."},
	}
	if len(res.Prompts) != len(want) {
		t.Fatalf("prompts %#v", res.Prompts)
	}
	for i, p := range res.Prompts {
		if p != want[i] {
			t.Fatalf("prompt %d %#v want %#v", i, p, want[i])
		}
		for _, r := range p.Text {
			if unicode.Is(unicode.Mn, r) {
				t.Fatalf("prompt %d contains a combining mark: %q", i, p.Text)
			}
		}
		if strings.Contains(p.Text, "<user_query>") || strings.Contains(p.Text, "<timestamp>") {
			t.Fatalf("harness tags leaked into prompt %d: %q", i, p.Text)
		}
		if strings.Contains(p.Text, "echo hello") || strings.Contains(p.Text, "tool_use") {
			t.Fatalf("tool call leaked into prompt %d: %q", i, p.Text)
		}
	}
}

func TestGrok2SkipsToolResultsSystemAndInfo(t *testing.T) {
	stream := strings.Join([]string{
		`{"role":"system","message":{"content":"You are an AI coding assistant."}}`,
		`{"role":"user","message":{"content":"<user_info>\nOS Version: linux\n\nWorkspace Path: /tmp/example-project\n</user_info>"}}`,
		`{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Monday, Dec 7, 2026, 12:00 AM (UTC+0)</timestamp>\n<user_query>\nSửa bug ở hàm login.\n</user_query>"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"I'll run a command."},{"type":"tool_use","id":"call-1","name":"Shell","input":{"command":"secret tool output"}}]}}`,
		`{"role":"tool","message":{"content":[{"type":"tool-result","toolCallId":"call-1","toolName":"Shell","result":"secret tool output"}]}}`,
		`{"role":"user","message":{"content":[{"type":"tool-result","toolCallId":"call-1","result":"secret tool output"},{"type":"text","text":"<user_query>\nShould not keep the tool output.\n</user_query>"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"done"}]}}`,
		// session.sqlite shape: content at the top level, no message wrapper.
		`{"role":"user","content":[{"type":"text","text":"<user_query>\nDạng sqlite.\n</user_query>"}]}`,
		`{"role":"tool","content":[{"type":"tool-result","toolCallId":"call-2","result":"secret tool output"}]}`,
	}, "\n")
	res, err := Extract(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors %v", res.Errors)
	}
	if len(res.Prompts) != 3 {
		t.Fatalf("prompts %#v", res.Prompts)
	}
	if res.Prompts[0].Line != 3 || res.Prompts[0].Text != "Sửa bug ở hàm login." {
		t.Fatalf("prompt 0 %#v", res.Prompts[0])
	}
	if res.Prompts[1].Line != 6 || res.Prompts[1].Text != "Should not keep the tool output." {
		t.Fatalf("prompt 1 %#v", res.Prompts[1])
	}
	if res.Prompts[2].Line != 8 || res.Prompts[2].Text != "Dạng sqlite." {
		t.Fatalf("prompt 2 %#v", res.Prompts[2])
	}
	for _, p := range res.Prompts {
		if strings.Contains(p.Text, "secret tool output") || strings.Contains(p.Text, "user_info") {
			t.Fatalf("non-prompt content leaked: %#v", p)
		}
	}
}

func TestGrok1ChatHistoryShape(t *testing.T) {
	// Synthetic 1.x chat_history.jsonl, matching the 1.0.92 research
	// note and grok-build ConversationItem serde (type tag, content
	// parts, optional prompt_index and synthetic_reason). No live 1.x
	// file was present on this machine.
	stream := strings.Join([]string{
		`{"type":"system","content":"You are Grok."}`,
		`{"type":"user","content":[{"type":"text","text":"<user_info>session prefix</user_info>"}]}`,
		`{"type":"user","synthetic_reason":"system_reminder","content":[{"type":"text","text":"<system-reminder>keep going</system-reminder>"}]}`,
		`{"type":"user","prompt_index":0,"content":[{"type":"text","text":"<timestamp>2026-11-27T00:00:01Z</timestamp>\n<user_query>\nSửa bug ở hàm login.\n</user_query>"}]}`,
		`{"type":"assistant","content":"I'll take a look.","tool_calls":[{"id":"c1","name":"Shell"}]}`,
		`{"type":"tool_result","tool_call_id":"c1","content":"secret tool output"}`,
		`{"type":"user","prompt_index":1,"content":[{"type":"text","text":"<user_query>\nThêm một test.\n</user_query>"}]}`,
		`{"type":"user","prompt_index":2,"content":[{"type":"text","text":"Không có tag truy vấn."}]}`,
	}, "\n")
	res, err := Extract(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors %v", res.Errors)
	}
	want := []struct {
		line int
		text string
	}{
		{4, "Sửa bug ở hàm login."},
		{7, "Thêm một test."},
		{8, "Không có tag truy vấn."},
	}
	if len(res.Prompts) != len(want) {
		t.Fatalf("prompts %#v", res.Prompts)
	}
	for i, w := range want {
		if res.Prompts[i].Line != w.line || res.Prompts[i].Text != w.text {
			t.Fatalf("prompt %d %#v want %+v", i, res.Prompts[i], w)
		}
		if strings.Contains(res.Prompts[i].Text, "secret tool output") {
			t.Fatalf("tool result leaked: %#v", res.Prompts[i])
		}
	}
	if res.Prompts[0].Timestamp != "2026-11-27T00:00:01Z" {
		t.Fatalf("timestamp %q", res.Prompts[0].Timestamp)
	}
}

func TestExtractFileMissingIsNotAnError(t *testing.T) {
	res, err := ExtractFile(filepath.Join(t.TempDir(), "missing", "no-such-session.jsonl"))
	if err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if len(res.Prompts) != 0 || len(res.Errors) != 0 {
		t.Fatalf("missing file yielded %#v", res)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "00000000-0000-4000-8000-000000000001.jsonl")
	body := `{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\nCó mặt.\n</user_query>"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = ExtractFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 || len(res.Prompts) != 1 || res.Prompts[0].Text != "Có mặt." {
		t.Fatalf("existing file %#v", res)
	}
	empty := filepath.Join(dir, "empty.jsonl")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = ExtractFile(empty)
	if err != nil || len(res.Prompts) != 0 || len(res.Errors) != 0 {
		t.Fatalf("empty file %v %#v", err, res)
	}
}

func TestClaudeRecordsStillUseTheClaudePath(t *testing.T) {
	// A Claude user record has type "user" and a message object. It must
	// not be parsed as Grok 1.x (top-level content) or 2.x (role).
	line := `{"type":"user","uuid":"00000000-0000-4000-8000-000000000011","sessionId":"00000000-0000-4000-8000-000000000001","timestamp":"2026-11-27T00:00:01Z","message":{"role":"user","content":"Giữ nguyên <system-reminder> chưa đóng"}}` + "\n"
	res, err := Extract(strings.NewReader(line))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 || len(res.Prompts) != 1 {
		t.Fatalf("%#v", res)
	}
	if res.Prompts[0].Text != "Giữ nguyên <system-reminder> chưa đóng" {
		t.Fatalf("text %q", res.Prompts[0].Text)
	}
	if res.Prompts[0].UUID == "" || res.Prompts[0].SessionID == "" {
		t.Fatalf("ids %#v", res.Prompts[0])
	}
}

func TestExtractFileDirectoryAndUnreadableAreErrors(t *testing.T) {
	dir := t.TempDir()
	res, err := ExtractFile(dir)
	if err == nil {
		t.Fatalf("directory: err=nil, result %#v", res)
	}
	if len(res.Prompts) != 0 || len(res.Errors) != 0 {
		t.Fatalf("directory: error %v with non-empty result %#v", err, res)
	}

	if os.Geteuid() == 0 {
		t.Skip("chmod 000 is still readable as root")
	}
	path := filepath.Join(dir, "unreadable.jsonl")
	body := `{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\nShould not be read.\n</user_query>"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	res, err = ExtractFile(path)
	if err == nil {
		t.Fatalf("unreadable file: err=nil, result %#v", res)
	}
	if len(res.Prompts) != 0 || len(res.Errors) != 0 {
		t.Fatalf("unreadable file: error %v with non-empty result %#v", err, res)
	}
}

func TestGrokNonUserLinesWithUserQueryYieldNoPrompt(t *testing.T) {
	query := "<user_query>quoted prompt</user_query>"
	stream := strings.Join([]string{
		// 2.x envelope
		`{"role":"assistant","message":{"content":[{"type":"text","text":"` + query + `"}]}}`,
		`{"role":"system","message":{"content":[{"type":"text","text":"` + query + `"}]}}`,
		`{"role":"tool","message":{"content":[{"type":"text","text":"` + query + `"}]}}`,
		// 1.x top-level shape
		`{"type":"assistant","content":"` + query + `"}`,
		`{"type":"system","content":"` + query + `"}`,
		`{"type":"tool_result","tool_call_id":"c1","content":"` + query + `"}`,
		`{"type":"tool","content":[{"type":"text","text":"` + query + `"}]}`,
		// A real user line so a broken skip is not hidden by an empty stream.
		`{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\nKept.\n</user_query>"}]}}`,
	}, "\n")
	res, err := Extract(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors %v", res.Errors)
	}
	if len(res.Prompts) != 1 || res.Prompts[0].Line != 8 || res.Prompts[0].Text != "Kept." {
		t.Fatalf("prompts %#v", res.Prompts)
	}
}

func TestGrok1SyntheticReasonAndIndexGates(t *testing.T) {
	// A synthetic_reason skip must win even when prompt_index and
	// <user_query> are both present. The 1.0.92 live note said typed
	// prompts have prompt_index; the extractor still accepts a
	// <user_query> with no prompt_index as a defensive fallback
	// (the field may be absent on sessions persisted before it
	// existed). That fallback is unverified.
	stream := strings.Join([]string{
		`{"type":"user","prompt_index":0,"synthetic_reason":"system_reminder","content":[{"type":"text","text":"<user_query>\nShould skip synthetic.\n</user_query>"}]}`,
		`{"type":"user","content":[{"type":"text","text":"<user_query>\nNo index but has query.\n</user_query>"}]}`,
		`{"type":"user","prompt_index":1,"content":[{"type":"text","text":"<user_query>\nHas both.\n</user_query>"}]}`,
	}, "\n")
	res, err := Extract(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors %v", res.Errors)
	}
	if len(res.Prompts) != 2 {
		t.Fatalf("prompts %#v", res.Prompts)
	}
	if res.Prompts[0].Line != 2 || res.Prompts[0].Text != "No index but has query." {
		t.Fatalf("prompt 0 %#v", res.Prompts[0])
	}
	if res.Prompts[1].Line != 3 || res.Prompts[1].Text != "Has both." {
		t.Fatalf("prompt 1 %#v", res.Prompts[1])
	}
}

func TestGrokInterruptAndNonTextBlocks(t *testing.T) {
	stream := strings.Join([]string{
		`{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\n[Request interrupted by user]\n</user_query>"}]}}`,
		`{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\n[Request interrupted by user for tool use]\n</user_query>"}]}}`,
		`{"type":"user","prompt_index":0,"content":[{"type":"text","text":"<user_query>\n[Request interrupted by user]\n</user_query>"}]}`,
		`{"role":"user","message":{"content":[{"type":"image","url":"/tmp/example-project/x.png"},{"type":"tool_use","id":"c1","name":"Shell","input":{"command":"secret tool output"}},{"type":"text","text":"<user_query>\nAfter non-text blocks.\n</user_query>"}]}}`,
		`{"role":"user","message":{"content":[{"type":"tool-result","result":"secret tool output"},{"type":"reasoning","text":"<user_query>\nNot a prompt.\n</user_query>"}]}}`,
		`{"type":"user","prompt_index":1,"content":[{"type":"image","url":"/tmp/example-project/y.png"}]}`,
	}, "\n")
	res, err := Extract(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors %v", res.Errors)
	}
	if len(res.Prompts) != 1 || res.Prompts[0].Line != 4 || res.Prompts[0].Text != "After non-text blocks." {
		t.Fatalf("prompts %#v", res.Prompts)
	}
	if strings.Contains(res.Prompts[0].Text, "secret tool output") {
		t.Fatalf("tool input leaked: %#v", res.Prompts[0])
	}
}
