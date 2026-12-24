package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/samplepath"
)

// insertRawRecords stores decoded rows as sent, the way an older sdf wrote
// content before selective storage. Insert no longer keeps those dropped
// payloads, so a legacy database has to be seeded by hand.
func insertRawRecords(t *testing.T, s *Store, recs []record.Record) {
	t.Helper()
	for _, rec := range recs {
		attrs, err := json.Marshal(rec.Attributes)
		if err != nil {
			t.Fatal(err)
		}
		res, err := json.Marshal(rec.Resource)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, start_unix_nano, end_unix_nano, time_unix_nano, attributes_json, resource_json, body, trace_id, span_id, parent_span_id, status_code, status_message) VALUES ('t', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rec.Signal, rec.ServiceName, rec.SessionID, rec.Name, rec.StartUnixNano, rec.EndUnixNano, rec.TimeUnixNano, string(attrs), string(res), rec.Body, rec.TraceID, rec.SpanID, rec.ParentSpanID, rec.StatusCode, rec.StatusMessage); err != nil {
			t.Fatal(err)
		}
	}
}

func decodeLeakSamples(t *testing.T) []record.Record {
	t.Helper()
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
	return sent
}

// legacyDB writes the leak samples with their content, as an sdf from before
// selective storage, in WAL mode, and clears the policy stamp.
func legacyDB(t *testing.T) (string, *Store) {
	t.Helper()
	db := filepath.Join(t.TempDir(), "t.sqlite")
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	insertRawRecords(t, s, decodeLeakSamples(t))
	if _, err := s.db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		t.Fatal(err)
	}
	// One more content row lands in the WAL.
	insertRawRecords(t, s, []record.Record{{Signal: "logs", Name: record.Str("claude_code.user_prompt"), ServiceName: record.Str("claude-code"),
		Attributes: map[string]any{"prompt": "SDF-LEAK-WAL-prompt", "event.name": "claude_code.user_prompt"}, Resource: map[string]any{}}})
	return db, s
}

func TestOpenNeverScrubsAndStampsOnlyNewDatabases(t *testing.T) {
	fresh, err := Open(filepath.Join(t.TempDir(), "new.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if needs, err := fresh.NeedsScrub(); err != nil || needs {
		t.Fatalf("a new database needs no scrub: %v %v", needs, err)
	}
	_ = fresh.Close()
	db, s := legacyDB(t)
	defer s.Close()
	if needs, err := s.NeedsScrub(); err != nil || !needs {
		t.Fatalf("legacy database: %v %v", needs, err)
	}
	if !dbContains(t, db, "SDF-LEAK-01-") || !dbContains(t, db, "SDF-LEAK-WAL-prompt") {
		t.Fatal("Open changed stored rows")
	}
}

func TestScrubRemovesStoredContent(t *testing.T) {
	db, s := legacyDB(t)
	defer s.Close()
	dry, err := s.Scrub(true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Changed == 0 || dry.Rows < dry.Changed || !dbContains(t, db, "SDF-LEAK-05-") || !dbContains(t, db, "SDF-LEAK-01-") {
		t.Fatalf("dry run %+v wrote or found nothing", dry)
	}
	res, err := s.Scrub(false)
	if err != nil {
		t.Fatal(err)
	}
	if res != dry {
		t.Fatalf("scrub %+v, dry run %+v", res, dry)
	}
	for _, kept := range []string{
		"SDF-LEAK-01-qwen_code_log_prompt",
		"SDF-LEAK-03-qwen_code_log_response_text",
		"SDF-LEAK-71-claude_code_log_prompt",
		"SDF-LEAK-73-claude_code_log_response_text",
		"SDF-LEAK-148-grok_error_message",
		"SDF-LEAK-WAL-prompt",
		"git commit -m 'SDF-LEAK-152-claude_commit_message'",
	} {
		if !dbContains(t, db, kept) {
			t.Fatalf("kept marker %s missing after scrub", kept)
		}
	}
	for _, dropped := range []string{
		"SDF-LEAK-05-qwen_code_log_tool_output",
		"SDF-LEAK-16-qwen_code_log_function_args",
		"SDF-LEAK-146-body_string",
		"SDF-LEAK-142-nested_prompt",
		"SDF-LEAK-75-claude_code_log_tool_output",
	} {
		if dbContains(t, db, dropped) {
			t.Fatalf("dropped marker %s left in the database files (main file, WAL, or free pages)", dropped)
		}
	}
	if needs, err := s.NeedsScrub(); err != nil || needs {
		t.Fatalf("still needs scrub: %v %v", needs, err)
	}
	known, err := s.KnownCommit("0123456789abcdef0123456789abcdef01234567")
	if err != nil || !known {
		t.Fatalf("commit lost: %v %v", known, err)
	}
	rows, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	tokens := 0
	for _, rec := range rows {
		if rec.Attributes[record.ContentKept] != nil {
			t.Fatalf("kept mark left: %v", rec.Attributes)
		}
		if n, ok := rec.Attributes["input_tokens"].(int64); ok && n == 1200 {
			tokens++
		}
	}
	if tokens != 4 {
		t.Fatalf("%d log rows kept input_tokens", tokens)
	}
	again, err := s.Scrub(false)
	if err != nil || again.Changed != 0 {
		t.Fatalf("second scrub %+v %v", again, err)
	}
}
