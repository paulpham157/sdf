//go:build e2e

package e2e

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/samplepath"
	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

func writeLegacyLeakDB(t *testing.T) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "telemetry.sqlite")
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, signal := range []string{"logs", "traces", "metrics"} {
		body, err := os.ReadFile(filepath.Join(samplepath.Dir(), "leak_"+signal+".json"))
		if err != nil {
			t.Fatal(err)
		}
		recs, err := otlp.Decode(signal, body, "application/json")
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range recs {
			attrs, err := json.Marshal(rec.Attributes)
			if err != nil {
				t.Fatal(err)
			}
			res, err := json.Marshal(rec.Resource)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := raw.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, start_unix_nano, end_unix_nano, time_unix_nano, attributes_json, resource_json, body, trace_id, span_id, parent_span_id, status_code, status_message) VALUES ('t', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				rec.Signal, rec.ServiceName, rec.SessionID, rec.Name, rec.StartUnixNano, rec.EndUnixNano, rec.TimeUnixNano, string(attrs), string(res), rec.Body, rec.TraceID, rec.SpanID, rec.ParentSpanID, rec.StatusCode, rec.StatusMessage); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := raw.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	return db
}

// A database written by an older sdf (content stored, no policy stamp):
// serve warns at start and does not change it; sdf redact applies the
// selective rules.
func TestSdfRedactScrubsALegacyDatabase(t *testing.T) {
	db := writeLegacyLeakDB(t)

	srv := startServeArgs(t, "--db", db)
	srv.stop(t)
	if !strings.Contains(srv.stderr.String(), "run: sdf redact --db "+db) {
		t.Fatalf("no legacy warning: %s", srv.stderr.String())
	}
	if !dbHas(t, db, "SDF-LEAK-01-") || !dbHas(t, db, "SDF-LEAK-05-") {
		t.Fatal("serve changed stored rows")
	}

	run := func(args ...string) (string, int) {
		out, err := exec.Command(binPath(t), args...).CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	// Review S8: redact refuses while a serve runs on the file (it would
	// fail exports with 500 and could write content after the stamp).
	srv = startServeArgs(t, "--db", db)
	out, code := run("redact", "--db", db)
	srv.stop(t)
	if code != 1 || !strings.Contains(out, "sdf serve (or another sdf redact) is using "+db) {
		t.Fatalf("redact under serve %d: %s", code, out)
	}
	before := summarize(t, db, "--json")
	out, code = run("redact", "--db", db, "--dry-run")
	if code != 0 || !strings.Contains(out, "rows would change; nothing written") || !dbHas(t, db, "SDF-LEAK-05-") {
		t.Fatalf("dry run %d: %s", code, out)
	}
	out, code = run("redact", "--db", db)
	if code != 0 || !strings.Contains(out, "rows scrubbed") || !strings.Contains(out, "file vacuumed") {
		t.Fatalf("redact %d: %s", code, out)
	}
	if _, err := os.Stat(db + ".bak"); err != nil {
		t.Fatalf("sdf redact wrote no backup: %v", err)
	}
	if !dbHas(t, db, "SDF-LEAK-01-qwen_code_log_prompt") || !dbHas(t, db, "SDF-LEAK-73-claude_code_log_response_text") {
		t.Fatal("kept prompt or response text missing after sdf redact")
	}
	for _, dropped := range []string{
		"SDF-LEAK-05-qwen_code_log_tool_output",
		"SDF-LEAK-16-qwen_code_log_function_args",
		"SDF-LEAK-146-body_string",
		"SDF-LEAK-142-nested_prompt",
	} {
		if dbHas(t, db, dropped) {
			t.Fatalf("dropped marker %s left after sdf redact", dropped)
		}
	}
	if sum := summarize(t, db, "--json"); !strings.Contains(sum, `"0123456789abcdef0123456789abcdef01234567"`) || !strings.Contains(sum, `"sample-leak-1"`) {
		t.Fatalf("summary lost the session or commit: %s", sum)
	}
	after := summarize(t, db, "--json")
	if tokenCost(before) != tokenCost(after) {
		t.Fatalf("cost or token totals changed:\nbefore %s\nafter %s", tokenCost(before), tokenCost(after))
	}
	out, code = run("redact", "--db", db)
	if code != 0 || !strings.Contains(out, "0 of ") {
		t.Fatalf("second redact %d: %s", code, out)
	}
	if dbHas(t, db, "SDF-LEAK-05-") || !dbHas(t, db, "SDF-LEAK-01-") {
		t.Fatal("second redact changed kept or dropped text")
	}
	srv = startServeArgs(t, "--db", db)
	srv.stop(t)
	if strings.Contains(srv.stderr.String(), "sdf redact") {
		t.Fatalf("warning after scrub: %s", srv.stderr.String())
	}
	if out, code := run("redact", "--db", filepath.Join(t.TempDir(), "missing.sqlite")); code != 1 || !strings.Contains(out, "does not exist") {
		t.Fatalf("missing db %d: %s", code, out)
	}
	other := filepath.Join(t.TempDir(), "other.sqlite")
	if raw, err := sql.Open("sqlite", other); err != nil {
		t.Fatal(err)
	} else if _, err := raw.Exec(`CREATE TABLE notes (x TEXT)`); err != nil {
		t.Fatal(err)
	} else {
		_ = raw.Close()
	}
	for _, args := range [][]string{{"redact", "--db", other, "--dry-run"}, {"redact", "--db", other}} {
		if out, code := run(args...); code != 1 || !strings.Contains(out, "not an sdf database") {
			t.Fatalf("%v %d: %s", args, code, out)
		}
	}
	if out, code := run("redact"); code != 2 || !strings.Contains(out, "--db PATH is required") {
		t.Fatalf("no --db %d: %s", code, out)
	}
}

func tokenCost(sum string) string {
	var report struct {
		Sessions []struct {
			Tokens          map[string]any `json:"tokens"`
			CostUSD         *float64       `json:"cost_usd"`
			ComputedCostUSD any            `json:"computed_cost_usd"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(sum), &report); err != nil {
		return sum
	}
	b, err := json.Marshal(report.Sessions)
	if err != nil {
		return sum
	}
	return string(b)
}
