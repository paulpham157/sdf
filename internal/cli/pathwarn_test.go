package cli_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/ledger"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/sessionread"
	"github.com/paulpham157/sdf/internal/store"
)

func TestReadSessionsFlagDefaultsOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_READ_SESSIONS", "")
	t.Setenv("SDF_STORE_CONTENT", "")
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	plantSessionFiles(t, home)
	base, done := startServeArgs(t, "--db", dbPath)
	stopServe(t, done)
	_ = base
	assertNoPathWrites(t, dbPath)
}

func TestReadSessionsDoesNotEnableStoreContent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_STORE_CONTENT", "")
	t.Setenv("SDF_READ_SESSIONS", "")
	dbPath := filepath.Join(home, "telemetry.sqlite")
	plantSessionFiles(t, home)
	_, done := startServeArgs(t, "--db", dbPath, "--read-sessions")
	waitForPathWrite(t, dbPath, "receiver.go")
	stopServe(t, done)

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.PathWrites()
	if err != nil {
		t.Fatal(err)
	}
	blob := pathWriteBlob(rows)
	for _, banned := range []string{"secret prompt", "Do not store", "tool stdout", "old_string", "new_string"} {
		if strings.Contains(blob, banned) {
			t.Fatalf("stored %q", banned)
		}
	}
	records, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("store-content rows %d", len(records))
	}
}

func TestReadSessionsEnvOnAndFlagOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_READ_SESSIONS", "1")
	dbPath := filepath.Join(home, "telemetry.sqlite")
	plantSessionFiles(t, home)
	_, done := startServeArgs(t, "--db", dbPath, "--read-sessions=0")
	time.Sleep(300 * time.Millisecond)
	stopServe(t, done)
	assertNoPathWrites(t, dbPath)
}

func TestSummaryWarnsOnceForOverlappingWrites(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dbPath := filepath.Join(home, "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 12, 14, 59, 0, 0, time.UTC)
	rows := []store.PathWrite{
		{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Branch: "main", Path: "receiver.go", Written: &base},
		{Agent: "grok", SessionID: "session-grok-a", Repo: "/tmp/proj", Branch: "other", Path: "receiver.go", Written: timePtr(base.Add(2 * time.Minute))},
		{Agent: "claude-code", SessionID: "session-claude-c", Repo: "/tmp/proj", Branch: "main", Path: "receiver.go", Written: timePtr(base.Add(time.Minute))},
		{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Branch: "main", Path: "other.go", Written: &base},
		{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Path: "alone.go", Written: &base},
		{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Path: "twice.go", Written: &base},
		{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Path: "twice.go", Written: timePtr(base.Add(time.Minute))},
		{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Path: "notime.go"},
		{Agent: "grok", SessionID: "session-grok-a", Repo: "/tmp/proj", Path: "notime.go", Written: &base},
		{Agent: "claude-code", SessionID: "session-claude-a", Repo: "/tmp/proj", Path: "far.go", Written: &base},
		{Agent: "grok", SessionID: "session-grok-a", Repo: "/tmp/proj", Path: "far.go", Written: timePtr(base.Add(2 * time.Hour))},
	}
	// other.go is one session on a different path: quiet, including when
	// that session's branch matches the overlapping receiver.go writes.
	for _, row := range rows {
		if err := db.PutPathWrite(row); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	out := run(t, "summary", "--db", dbPath)
	if out.code != 0 {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	if strings.Count(out.stdout, "warning:") != 1 {
		t.Fatalf("warnings in text:\n%s", out.stdout)
	}
	if !strings.Contains(out.stdout, "/tmp/proj") || !strings.Contains(out.stdout, "receiver.go") {
		t.Fatalf("%s", out.stdout)
	}
	if !strings.Contains(out.stdout, "session-claude-a") || !strings.Contains(out.stdout, "session-grok-a") || !strings.Contains(out.stdout, "session-claude-c") {
		t.Fatalf("%s", out.stdout)
	}
	for _, quiet := range []string{"other.go", "alone.go", "twice.go", "notime.go", "far.go", "secret prompt", "stdout"} {
		if strings.Contains(out.stdout, quiet) && quiet != "other.go" {
			t.Fatalf("text names %q\n%s", quiet, out.stdout)
		}
	}
	if strings.Contains(out.stdout, "other.go") || strings.Contains(out.stdout, "branch") {
		t.Fatalf("quiet path or branch leaked\n%s", out.stdout)
	}

	js := run(t, "summary", "--db", dbPath, "--json")
	var doc struct {
		PathWarnings []struct {
			Repo       string   `json:"repo"`
			Path       string   `json:"path"`
			SessionIDs []string `json:"session_ids"`
		} `json:"path_warnings"`
	}
	if err := json.Unmarshal([]byte(js.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.PathWarnings) != 1 || doc.PathWarnings[0].Path != "receiver.go" || doc.PathWarnings[0].Repo != "/tmp/proj" {
		t.Fatalf("%+v", doc.PathWarnings)
	}
	if len(doc.PathWarnings[0].SessionIDs) != 3 {
		t.Fatalf("%+v", doc.PathWarnings[0].SessionIDs)
	}
}

func TestRedactRemovesPathWritesAndTheWarning(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 12, 14, 59, 0, 0, time.UTC)
	for _, id := range []string{"session-claude-a", "session-grok-a"} {
		if err := db.PutPathWrite(store.PathWrite{Agent: "claude-code", SessionID: id, Repo: "/tmp/proj", Path: "receiver.go", Written: &when}); err != nil {
			t.Fatal(err)
		}
	}
	// A prompt-like record stays subject to the existing redact path.
	body := "typed prompt that redact already drops"
	if _, err := db.Insert([]record.Record{{
		Signal:     "logs",
		SessionID:  record.Str("session-claude-a"),
		Name:       record.Str("user_prompt"),
		Body:       &body,
		Attributes: map[string]any{"prompt": body},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	out := run(t, "redact", "--db", dbPath)
	if out.code != 0 {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	summary := run(t, "summary", "--db", dbPath)
	if strings.Contains(summary.stdout, "receiver.go") || strings.Contains(summary.stdout, "path_warnings") {
		t.Fatalf("warning survived redact:\n%s", summary.stdout)
	}
	js := run(t, "summary", "--db", dbPath, "--json")
	if strings.Contains(js.stdout, "receiver.go") {
		t.Fatalf("%s", js.stdout)
	}
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM path_writes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("path_writes %d", n)
	}
}

func TestAuditDoesNotPrintPathWarning(t *testing.T) {
	path, head := seedLedger(t)
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 12, 14, 59, 0, 0, time.UTC)
	for _, id := range []string{"session-claude-a", "session-grok-a"} {
		if err := db.PutPathWrite(store.PathWrite{Agent: "claude-code", SessionID: id, Repo: "/tmp/proj", Path: "receiver.go", Written: &when}); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	t.Setenv("SDF_DB", dbPath)

	out := run(t, "audit", "verify", "--ledger", path)
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	if !strings.Contains(out.stdout, "ledger intact") || !strings.Contains(out.stdout, head.EntryHash) {
		t.Fatalf("%q", out.stdout)
	}
	if strings.Contains(out.stdout, "receiver.go") || strings.Contains(out.stdout, "session-claude-a") || strings.Contains(strings.ToLower(out.stdout), "overlapping") {
		t.Fatalf("audit printed the path warning:\n%s", out.stdout)
	}
	_ = ledger.Entry{}
}

func TestServeJSONReadSessionsPassesThrough(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_READ_SESSIONS", "")
	cfgDir := filepath.Join(home, ".sdf", "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(home, "telemetry.sqlite")
	body := "{\n  \"host\": \"127.0.0.1\",\n  \"read_sessions\": true,\n  \"db\": " + jsonString(dbPath) + "\n}\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "serve.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	plantSessionFiles(t, home)
	bin := daemonBinary(t)
	httpPort := freePort(t)
	grpcPort := freePort(t)
	env := append(os.Environ(), "HOME="+home)
	start := exec.Command(bin, "start", "--no-ui", "--port", httpPort, "--grpc-port", grpcPort)
	start.Env = env
	out, err := start.CombinedOutput()
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		stop := exec.Command(bin, "stop")
		stop.Env = env
		_ = stop.Run()
	})
	waitForPathWrite(t, dbPath, "receiver.go")
	stop := exec.Command(bin, "stop")
	stop.Env = env
	if stopOut, err := stop.CombinedOutput(); err != nil {
		t.Fatalf("stop: %v\n%s", err, stopOut)
	}
}

func TestSummaryWarnsForClaudeAndGrokUserTimestamp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	claude := filepath.Join(home, ".claude", "projects", "-tmp-proj", "session-claude-a.jsonl")
	timed := filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-a", "session-grok-a.jsonl")
	untimed := filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-b", "session-grok-b.jsonl")
	writeLines(t, claude, `{"type":"assistant","sessionId":"session-claude-a","timestamp":"2026-12-12T14:59:00Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Write","input":{"file_path":"receiver.go"}}]}}`)
	writeLines(t, timed, strings.Join([]string{
		`{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Saturday, Dec 12, 2026, 10:00 PM (UTC+7)</timestamp>\n<user_query>\nPlease edit receiver.go. Do not store this query.\n</user_query>"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"tool_use","name":"StrReplace","input":{"path":"receiver.go","old_string":"before","new_string":"after"}}]}}`,
	}, "\n"))
	writeLines(t, untimed, `{"role":"assistant","message":{"content":[{"type":"tool_use","name":"StrReplace","input":{"path":"receiver.go","old_string":"before","new_string":"after"}}]}}`)

	dbPath := filepath.Join(home, "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	writes, err := sessionread.Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range writes {
		if err := db.PutPathWrite(store.PathWrite{
			Agent: w.Agent, SessionID: w.SessionID, Repo: w.Repo, Branch: w.Branch, Path: w.Path, Written: w.Written,
		}); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	out := run(t, "summary", "--db", dbPath)
	if out.code != 0 {
		t.Fatalf("%d %s %s", out.code, out.stdout, out.stderr)
	}
	if strings.Count(out.stdout, "warning:") != 1 {
		t.Fatalf("warnings:\n%s", out.stdout)
	}
	if !strings.Contains(out.stdout, "receiver.go") || !strings.Contains(out.stdout, "session-claude-a") || !strings.Contains(out.stdout, "session-grok-a") {
		t.Fatalf("%s", out.stdout)
	}
	if strings.Contains(out.stdout, "session-grok-b") || strings.Contains(out.stdout, "old_string") || strings.Contains(out.stdout, "Please edit") || strings.Contains(out.stdout, "Saturday") {
		t.Fatalf("untimed session or transcript text leaked:\n%s", out.stdout)
	}
}

func plantSessionFiles(t *testing.T, home string) {
	t.Helper()
	writes := []sessionread.Write{}
	_ = writes
	claude := filepath.Join(home, ".claude", "projects", "-tmp-proj", "session-claude-a.jsonl")
	grok := filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-a", "session-grok-a.jsonl")
	writeLines(t, claude, `{"type":"assistant","sessionId":"session-claude-a","timestamp":"2026-12-12T14:59:00Z","message":{"role":"assistant","content":[{"type":"text","text":"secret prompt text must not be stored"},{"type":"tool_use","name":"Write","input":{"file_path":"receiver.go","content":"secret prompt text must not be stored"}}]}}`)
	writeLines(t, grok, `{"role":"assistant","timestamp":"2026-12-12T15:00:00Z","message":{"content":[{"type":"tool_use","name":"search_replace","input":{"path":"receiver.go","old_string":"tool stdout that must not be stored","new_string":"x"}},{"type":"tool_result","content":"tool stdout that must not be stored"}]}}`)
}

func writeLines(t *testing.T, path, line string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertNoPathWrites(t *testing.T, dbPath string) {
	t.Helper()
	if _, err := os.Stat(dbPath); err != nil {
		return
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
	if len(rows) != 0 {
		t.Fatalf("path writes stored with the flag off: %+v", rows)
	}
}

func waitForPathWrite(t *testing.T, dbPath, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		db, err := store.Open(dbPath)
		if err == nil {
			rows, rerr := db.PathWrites()
			_ = db.Close()
			if rerr == nil {
				for _, row := range rows {
					if row.Path == path {
						return
					}
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for path write %s", path)
}

func pathWriteBlob(rows []store.PathWrite) string {
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(row.Agent)
		b.WriteByte('\n')
		b.WriteString(row.SessionID)
		b.WriteByte('\n')
		b.WriteString(row.Repo)
		b.WriteByte('\n')
		b.WriteString(row.Branch)
		b.WriteByte('\n')
		b.WriteString(row.Path)
		b.WriteByte('\n')
	}
	return b.String()
}

func timePtr(t time.Time) *time.Time { return &t }

func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}
