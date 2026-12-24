package store

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/samplepath"
)

func TestInsertDropsQwenToolArgumentsAndErrorText(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "t.sqlite")
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	var sent []record.Record
	for signal, name := range map[string]string{"logs": "qwen_logs.json", "traces": "qwen_traces.json"} {
		body, err := os.ReadFile(filepath.Join(samplepath.Dir(), name))
		if err != nil {
			t.Fatal(err)
		}
		recs, err := otlp.Decode(signal, body, "application/json")
		if err != nil {
			t.Fatal(err)
		}
		sent = append(sent, recs...)
	}
	argsBefore := 0
	for _, rec := range sent {
		if _, ok := rec.Attributes["function_args"]; ok {
			argsBefore++
		}
	}
	if argsBefore != 5 {
		t.Fatalf("decoded %d function_args, want 5", argsBefore)
	}
	if _, err := s.Insert(sent); err != nil {
		t.Fatal(err)
	}
	// The caller's records are not modified.
	argsAfter := 0
	for _, rec := range sent {
		if _, ok := rec.Attributes["function_args"]; ok {
			argsAfter++
		}
	}
	if argsAfter != argsBefore {
		t.Fatalf("Insert changed the caller's records: %d of %d function_args left", argsAfter, argsBefore)
	}
	loaded, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var sawCommand, sawError, sawPath bool
	for _, rec := range loaded {
		if _, ok := rec.Attributes["function_args"]; ok {
			t.Fatalf("function_args kept on %s", deref(rec.Name))
		}
		blob := deref(rec.Name) + " " + deref(rec.Body)
		for k, v := range rec.Attributes {
			if s, ok := v.(string); ok {
				blob += " " + k + "=" + s
			}
		}
		if strings.Contains(blob, "go test ./internal/summary") {
			sawCommand = true
		}
		if strings.Contains(blob, "SDF-FIXTURE-SECRET-stderr") {
			sawError = true
		}
		if strings.Contains(blob, "reset.go") {
			sawPath = true
		}
		if rec.Attributes["event.name"] != "qwen-code.tool_call" {
			continue
		}
		calls++
		if rec.Attributes["function_name"] == nil || rec.Attributes["call_id"] == nil || rec.Attributes["duration_ms"] == nil || rec.Attributes["success"] == nil {
			t.Fatalf("tool call lost its metadata: %v", rec.Attributes)
		}
		if n, ok := rec.Attributes["function_args_bytes"].(int64); !ok || n <= 2 {
			t.Fatalf("function_args_bytes %v", rec.Attributes["function_args_bytes"])
		}
		if rec.Attributes["function_name"] == "run_shell_command" {
			if rec.Attributes["error.type"] != "tool_error" {
				t.Fatalf("failed call: %v", rec.Attributes)
			}
		}
		if rec.Attributes["function_name"] == "write_file" {
			if _, ok := rec.Attributes["function_args"]; ok {
				t.Fatalf("write payload kept: %v", rec.Attributes)
			}
		}
	}
	if calls != 5 {
		t.Fatalf("%d tool_call logs", calls)
	}
	if !sawCommand {
		t.Fatal("failed shell command was not stored")
	}
	if !sawError {
		t.Fatal("failed tool error text was not stored")
	}
	if !sawPath {
		t.Fatal("edited path was not stored")
	}
	files, _ := filepath.Glob(db + "*")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("func reset()")) {
			t.Fatalf("%s contains the write_file payload", filepath.Base(path))
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Workspace or system Qwen settings can turn includeSensitiveSpanAttributes
// and logPrompts back on over what sdf init writes. GenAI content attributes
// still never reach SQLite. The hook error text and ERROR status stay.
func TestInsertDropsGenAIContentAndHookErrors(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "t.sqlite")
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	var sent []record.Record
	for signal, name := range map[string]string{"logs": "qwen_sensitive_logs.json", "traces": "qwen_sensitive_traces.json"} {
		body, err := os.ReadFile(filepath.Join(samplepath.Dir(), name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(body, []byte("SDF-FIXTURE-SECRET")) {
			t.Fatalf("%s has no marker", name)
		}
		recs, err := otlp.Decode(signal, body, "application/json")
		if err != nil {
			t.Fatal(err)
		}
		sent = append(sent, recs...)
	}
	if _, err := s.Insert(sent); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(loaded) != len(sent) {
		t.Fatalf("loaded %d of %d", len(loaded), len(sent))
	}
	hooks := 0
	dropped := []string{"gen_ai.tool.call.arguments", "gen_ai.tool.call.result", "gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.system_instructions"}
	for _, rec := range loaded {
		for _, key := range dropped {
			if _, ok := rec.Attributes[key]; ok {
				t.Fatalf("%s kept on %s", key, deref(rec.Name))
			}
		}
		if deref(rec.Name) == "qwen-code.hook" {
			hooks++
			errText, _ := rec.Attributes["error"].(string)
			if rec.StatusCode != "ERROR" || errText == "" || !strings.Contains(errText, "hook stderr") || deref(rec.StatusMessage) != errText {
				t.Fatalf("hook span: %v %q %q", rec.Attributes, deref(rec.StatusMessage), rec.StatusCode)
			}
		}
		if deref(rec.Name) == "qwen-code.llm_request" && rec.Attributes["gen_ai.usage.input_tokens"] == nil {
			t.Fatalf("llm_request lost its usage: %v", rec.Attributes)
		}
	}
	if hooks != 1 {
		t.Fatalf("%d hook spans", hooks)
	}
	files, _ := filepath.Glob(db + "*")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"sk-fixture", "BEGIN KEY", "SDF-FIXTURE-SECRET QWEN.md", "SDF-FIXTURE-SECRET prompt"} {
			if bytes.Contains(raw, []byte(banned)) {
				t.Fatalf("%s contains %q", filepath.Base(path), banned)
			}
		}
		if !bytes.Contains(raw, []byte("hook stderr")) {
			t.Fatalf("%s dropped the hook error text", filepath.Base(path))
		}
	}
}

func insertLeakSamples(t *testing.T, keep func(record.Record) bool) (string, []record.Record, *Store) {
	t.Helper()
	db := filepath.Join(t.TempDir(), "t.sqlite")
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	s.KeepContent(keep)
	var sent []record.Record
	for _, signal := range []string{"logs", "traces", "metrics"} {
		body, err := os.ReadFile(filepath.Join(samplepath.Dir(), "leak_"+signal+".json"))
		if err != nil {
			t.Fatal(err)
		}
		recs, err := otlp.Decode(signal, body, "application/json")
		if err != nil {
			t.Fatal(err)
		}
		sent = append(sent, recs...)
	}
	if _, err := s.Insert(sent); err != nil {
		t.Fatal(err)
	}
	return db, sent, s
}

func dbContains(t *testing.T, db, needle string) bool {
	t.Helper()
	files, _ := filepath.Glob(db + "*")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(needle)) {
			return true
		}
	}
	return false
}

// Review's harness (/tmp/r212) as samples: prompt, tool, message, and error
// text from every agent. Selective storage keeps prompt, response, command,
// failed output, and error text, and drops the other leak markers.
func TestInsertStoresNoContentByDefault(t *testing.T) {
	db, _, s := insertLeakSamples(t, nil)
	known, err := s.KnownCommit("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !known {
		t.Fatal("the commit in tool_parameters is no longer known")
	}
	if !dbContains(t, db, "SDF-LEAK-71-claude_code_log_prompt") {
		t.Fatal("prompt text was not stored")
	}
	if !dbContains(t, db, "SDF-LEAK-73-claude_code_log_response_text") {
		t.Fatal("response text was not stored")
	}
	for _, dropped := range []string{
		"SDF-LEAK-05-qwen_code_log_tool_output",
		"SDF-LEAK-16-qwen_code_log_function_args",
		"SDF-LEAK-146-body_string",
		"SDF-LEAK-142-nested_prompt",
	} {
		if dbContains(t, db, dropped) {
			t.Fatalf("dropped marker %s reached the database", dropped)
		}
	}
	if dbContains(t, db, `"sdf.content":"kept"`) || dbContains(t, db, "sdf.content=kept") {
		t.Fatal("sdf.content=kept was written")
	}
	kept := 0
	for _, rec := range loaded {
		if rec.Attributes["input_tokens"] == int64(1200) || rec.Attributes["gen_ai.usage.input_tokens"] == int64(1200) {
			kept++
		}
		if rec.Attributes[record.ContentKept] != nil {
			t.Fatalf("marked kept: %v", rec.Attributes)
		}
	}
	if kept != 8 {
		t.Fatalf("%d records kept their token counts, want 8", kept)
	}
}

func TestInsertKeepsContentOnlyWhenAsked(t *testing.T) {
	db, sent, s := insertLeakSamples(t, func(rec record.Record) bool { return deref(rec.ServiceName) == "claude-code" })
	_ = s.Close()
	if !dbContains(t, db, "SDF-LEAK-71-claude_code_log_prompt") || !dbContains(t, db, "SDF-LEAK-01-qwen_code_log_prompt") {
		t.Fatal("KeepContent created a second mode that dropped or kept by agent")
	}
	for _, dropped := range []string{
		"SDF-LEAK-05-qwen_code_log_tool_output",
		"SDF-LEAK-75-claude_code_log_tool_output",
		"SDF-LEAK-16-qwen_code_log_function_args",
		"SDF-LEAK-146-body_string",
	} {
		if dbContains(t, db, dropped) {
			t.Fatalf("dropped marker %s reached the database", dropped)
		}
	}
	_ = sent
}
