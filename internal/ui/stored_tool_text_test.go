package ui_test

import (
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/record"
)

const (
	uiStoredSession = "session-ui-stored-text-578"
	uiPlainSession  = "session-ui-plain-tool-578"

	uiReadPath  = "/tmp/sdf-578/ui-notes.txt"
	uiEditPath  = "/tmp/sdf-578/ui-main.go"
	uiPassCmd   = "echo SDF578_UI_PASS_CMD"
	uiFailCmd   = "echo SDF578_UI_FAIL_CMD; exit 7"
	uiFailTail  = "SDF578_UI_FAIL_TAIL permission denied"
	uiPassOut   = "SDF578_UI_PASS_OUT must stay hidden"
	uiReadOut   = "SDF578_UI_READ_OUT must stay hidden"
	uiEditOld   = "SDF578_UI_EDIT_OLD must stay hidden"
	uiEditNew   = "SDF578_UI_EDIT_NEW must stay hidden"
	uiReasonOne = "SDF578_UI_REASON_ONE first stored block"
	uiReasonTwo = "SDF578_UI_REASON_TWO second stored block"

	uiReadID  = "ui-call-read-578"
	uiEditID  = "ui-call-edit-578"
	uiPassID  = "ui-call-pass-578"
	uiFailID  = "ui-call-fail-578"
	uiPlainID = "ui-plain-1"
)

func TestSessionPageShowsStoredToolFieldsAndReasoning(t *testing.T) {
	db := openDB(t)
	session := uiStoredSession
	if _, err := db.Insert([]record.Record{
		uiGrokToolResult(session, 1_000, map[string]any{
			"tool_name": "read_file", "tool_use_id": uiReadID, "success": true, "duration_ms": 8,
			"tool_parameters": map[string]any{"file_path": uiReadPath},
			"tool_output":     uiReadOut,
		}),
		uiGrokToolResult(session, 2_000, map[string]any{
			"tool_name": "search_replace", "tool_use_id": uiEditID, "success": true, "duration_ms": 9,
			"tool_parameters": map[string]any{
				"file_path": uiEditPath, "old_string": uiEditOld, "new_string": uiEditNew, "content": uiEditNew,
			},
		}),
		uiGrokToolResult(session, 3_000, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": uiPassID, "success": true, "duration_ms": 11,
			"full_command": uiPassCmd, "tool_output": uiPassOut,
		}),
		uiGrokToolResult(session, 4_000, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": uiFailID, "success": false, "duration_ms": 13,
			"exit_code": 7, "full_command": uiFailCmd, "tool_output": uiFailTail,
		}),
		uiReasoningRow(session, 5_000, 0, uiReasonOne),
		uiReasoningRow(session, 6_000, 1, uiReasonTwo),
	}); err != nil {
		t.Fatal(err)
	}
	srv := startUI(t, db)
	page := renderedPageAt(t, srv, "#/sessions/"+session)
	for _, want := range []string{uiReadPath, uiEditPath, uiPassCmd, uiFailCmd, uiFailTail, uiReasonOne, uiReasonTwo} {
		if !strings.Contains(page, want) {
			t.Fatalf("session page omitted stored text %q:\n%s", want, page)
		}
	}
	first := strings.Index(page, uiReasonOne)
	second := strings.Index(page, uiReasonTwo)
	if first > second {
		t.Fatalf("session page printed reasoning out of stored order:\n%s", page)
	}
	for _, dropped := range []string{uiPassOut, uiReadOut, uiEditOld, uiEditNew} {
		if strings.Contains(page, dropped) {
			t.Fatalf("session page printed dropped content %q:\n%s", dropped, page)
		}
	}
	summary := apiSummary(t, srv)
	for _, want := range []string{uiReadPath, uiPassCmd, uiFailTail, uiReasonOne, uiReasonTwo} {
		if !strings.Contains(summary, want) {
			t.Fatalf("api summary omitted stored text %q:\n%s", want, summary)
		}
	}
}

func TestSessionPageKeepsMetadataOnlyToolLine(t *testing.T) {
	db := openDB(t)
	session := uiPlainSession
	if _, err := db.Insert([]record.Record{
		uiGrokToolResult(session, 1_000, map[string]any{
			"tool_name": "bash", "tool_use_id": uiPlainID, "success": true, "duration_ms": 12,
		}),
	}); err != nil {
		t.Fatal(err)
	}
	srv := startUI(t, db)
	page := renderedPageAt(t, srv, "#/sessions/"+session)
	for _, want := range []string{"bash", uiPlainID, "success true"} {
		if !strings.Contains(page, want) {
			t.Fatalf("plain session page omitted %q:\n%s", want, page)
		}
	}
	for _, invented := range []string{uiReadPath, uiPassCmd, uiFailTail, uiReasonOne, uiPassOut} {
		if strings.Contains(page, invented) {
			t.Fatalf("plain session page invented %q:\n%s", invented, page)
		}
	}
}

func uiGrokToolResult(session string, when int64, attrs map[string]any) record.Record {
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

func uiReasoningRow(session string, when, order int64, text string) record.Record {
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
