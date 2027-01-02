package cli_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/cli"
	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/sdfserver"
	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

const (
	selSession     = "grok-selective-session-1"
	selPrompt      = "Read notes.txt, edit main.go, then run the two shell commands."
	selResponse    = "Read notes.txt, edited main.go, and the second command failed."
	selReadOut     = "READ_FILE_OUTPUT_MARKER notes.txt body that sdf must not keep"
	selEditOld     = "OLD_STRING_PAYLOAD_MARKER"
	selEditNew     = "NEW_STRING_PAYLOAD_MARKER"
	selPassCmd     = "echo SELECTIVE_PASS_CMD"
	selFailCmd     = "echo SELECTIVE_FAIL_CMD; exit 7"
	selFailHead    = "FAIL_OUTPUT_HEAD_MARKER"
	selFailTail    = "FAIL_OUTPUT_TAIL_MARKER"
	selPassOut     = "PASS_OUTPUT_MARKER must not be stored"
	selPassID      = "call-pass-1"
	selFailID      = "call-fail-1"
	selReadID      = "call-read-1"
	selEditID      = "call-edit-1"
	selCommitSHA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	selHookSHA     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	selLinkedSHA   = "cccccccccccccccccccccccccccccccccccccccc"
	selUnlinkedSHA = "dddddddddddddddddddddddddddddddddddddddd"
)

func TestSelectiveStorageFreshGrokSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_STORE_CONTENT", "")
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	base, done := startSelectiveServe(t, dbPath)
	post := postOTLP(t, base+"/v1/logs", "", grokSessionLogs(home))
	if post.statusCode != 200 {
		t.Fatalf("POST logs: %d %s", post.statusCode, post.body)
	}
	stopServe(t, done)

	blob := storeBlob(t, dbPath)
	if !strings.Contains(blob, selPrompt) {
		t.Fatal("fresh store dropped the task prompt")
	}
	if !strings.Contains(blob, selResponse) {
		t.Fatal("fresh store dropped the final response text")
	}
	if strings.Contains(blob, selReadOut) {
		t.Fatal("fresh store kept read_file output")
	}
	if !strings.Contains(blob, "~/src/main.go") && !strings.Contains(blob, home+"/src/main.go") {
		t.Fatal("fresh store dropped the edited path")
	}
	if strings.Contains(blob, selEditOld) || strings.Contains(blob, selEditNew) {
		t.Fatal("fresh store kept the edit payload")
	}
	if !strings.Contains(blob, selPassCmd) {
		t.Fatal("fresh store dropped the passing shell command")
	}
	if strings.Contains(blob, selPassOut) {
		t.Fatal("fresh store kept a successful command's output")
	}
	if !strings.Contains(blob, selFailCmd) {
		t.Fatal("fresh store dropped the failing shell command")
	}
	if !strings.Contains(blob, selFailTail) {
		t.Fatal("fresh store dropped the failing command output tail")
	}
}

func TestSelectiveStorageKeepsEachShellCommandOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	ingestLogs(t, dbPath, grokSessionLogs(home))
	blob := storeBlob(t, dbPath)
	if n := strings.Count(blob, selPassCmd); n != 1 {
		t.Fatalf("passing command stored %d times, want once per tool_use_id", n)
	}
	if n := strings.Count(blob, selFailCmd); n != 1 {
		t.Fatalf("failing command stored %d times, want once per tool_use_id", n)
	}
}

func TestRemovedStoreContentFlagAndEnvExit2(t *testing.T) {
	t.Setenv("SDF_STORE_CONTENT", "")
	db := filepath.Join(t.TempDir(), "telemetry.sqlite")

	serve := runUntilExit(t, 3*time.Second, "serve", "--store-content", "--db", db, "--port", "0")
	assertSelectiveAlwaysOn(t, "sdf serve --store-content", serve)

	t.Setenv("SDF_STORE_CONTENT", "all")
	env := runUntilExit(t, 3*time.Second, "serve", "--db", db, "--port", "0")
	assertSelectiveAlwaysOn(t, "SDF_STORE_CONTENT=all", env)
	t.Setenv("SDF_STORE_CONTENT", "")

	_, serverDB := serverAuth(t)
	server := runServerUntilExit(t, 3*time.Second, "--store-content", "--db", serverDB, "--port", "0", "--grpc-port", "0", "--no-ui")
	assertSelectiveAlwaysOn(t, "sdf-server --store-content", server)
}

func TestSelectiveRedactMigratesRawStore(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "telemetry.sqlite")
	writeRawContentStore(t, dbPath, true)

	beforeSummary := summaryTotals(t, dbPath)
	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeSize := beforeInfo.Size()
	beforeNames := dirNames(t, dir)

	out := run(t, "redact", "--db", dbPath)
	if out.code != 0 {
		t.Fatalf("sdf redact: %d %s%s", out.code, out.stdout, out.stderr)
	}
	if !strings.Contains(strings.ToLower(out.stdout), "byte") {
		t.Fatalf("sdf redact did not print bytes before and after: %q", out.stdout)
	}
	if !strings.Contains(out.stdout, fmt.Sprint(beforeSize)) && !hasTwoSizes(out.stdout) {
		t.Fatalf("sdf redact output missing byte counts: %q", out.stdout)
	}

	afterNames := dirNames(t, dir)
	if !backupBesideStore(beforeNames, afterNames, filepath.Base(dbPath)) {
		t.Fatalf("sdf redact wrote no backup next to the store: before %v after %v", beforeNames, afterNames)
	}

	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Size()*5 > beforeSize {
		t.Fatalf("store shrank from %d to %d, want at least 80%%", beforeSize, afterInfo.Size())
	}
	afterSummary := summaryTotals(t, dbPath)
	if beforeSummary != afterSummary {
		t.Fatalf("summary totals changed: before %s after %s", beforeSummary, afterSummary)
	}

	blob := storeBlob(t, dbPath)
	if !strings.Contains(blob, selPrompt) {
		t.Fatal("sdf redact dropped the kept prompt")
	}
	if strings.Contains(blob, selReadOut) {
		t.Fatal("sdf redact kept read_file output")
	}
}

func TestSelectiveRedactSecondRunChangesNothing(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	writeRawContentStore(t, dbPath, false)
	first := run(t, "redact", "--db", dbPath)
	if first.code != 0 {
		t.Fatalf("first redact: %d %s%s", first.code, first.stdout, first.stderr)
	}
	before := storeBlob(t, dbPath)
	if !strings.Contains(before, selPrompt) {
		t.Fatal("first sdf redact dropped the kept prompt")
	}
	second := run(t, "redact", "--db", dbPath)
	if second.code != 0 {
		t.Fatalf("second redact: %d %s%s", second.code, second.stdout, second.stderr)
	}
	after := storeBlob(t, dbPath)
	if before != after {
		t.Fatal("second sdf redact changed stored rows")
	}
}

func TestSelectiveStorageRedactsSecretInKeptPrompt(t *testing.T) {
	secret := "s" + "k-" + "SelectiveFakeToken0123456789abcd"
	prompt := "use this key " + secret + " please"
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	body := grokLogsJSON([]map[string]any{
		{"name": "grok_code.user_prompt", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.user_prompt",
			"prompt": prompt, "user_prompt": prompt,
		}},
	})
	ingestLogs(t, dbPath, body)
	blob := storeBlob(t, dbPath)
	if strings.Contains(blob, secret) {
		t.Fatal("secret-shaped token was stored in the kept prompt")
	}
	if !strings.Contains(blob, "<REDACTED>") {
		t.Fatal("kept prompt did not store the secret-shaped token as <REDACTED>")
	}
}

func TestSelectiveStorageKeepsGitCommitLinks(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	writeCommitStore(t, dbPath)

	db := openStore(t, dbPath)
	known, err := db.KnownCommit(selCommitSHA)
	if err != nil || !known {
		t.Fatalf("ingest lost git_commit_id inside tool_parameters: %v %v", known, err)
	}
	hookKnown, err := db.KnownCommit(selHookSHA)
	if err != nil || !hookKnown {
		t.Fatalf("ingest lost sdf.git.commit revision: %v %v", hookKnown, err)
	}
	_ = db.Close()

	mustRun(t, "decision", "add", "--db", dbPath, "--id", "keep-commits", "--status", "decision", "--statement", "Keep commit links across selective storage.")
	mustRun(t, "decision", "link", "--db", dbPath, "--relation", "implements", "--from", "commit:"+selLinkedSHA, "--to", "decision:keep-commits")

	before, beforeOut := auditJSON(t, "--db", dbPath)
	if beforeOut.code != 0 && beforeOut.code != 1 {
		t.Fatalf("audit before: %d %s", beforeOut.code, beforeOut.stderr)
	}
	beforeEdges := implementsFromCommits(t, dbPath)

	redact := run(t, "redact", "--db", dbPath)
	if redact.code != 0 {
		t.Fatalf("redact: %d %s%s", redact.code, redact.stdout, redact.stderr)
	}

	db = openStore(t, dbPath)
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	var sawCopy, sawHook bool
	for _, rec := range rows {
		if rec.Attributes["sdf.git_commit_id"] == selCommitSHA {
			sawCopy = true
		}
		if rec.Attributes["vcs.ref.head.revision"] == selHookSHA {
			sawHook = true
		}
		if _, ok := rec.Attributes["tool_parameters"]; ok {
			t.Fatal("sdf redact left tool_parameters")
		}
	}
	if !sawCopy {
		t.Fatal("sdf redact dropped sdf.git_commit_id copied from tool_parameters")
	}
	if !sawHook {
		t.Fatal("sdf redact dropped vcs.ref.head.revision")
	}

	after, afterOut := auditJSON(t, "--db", dbPath)
	if afterOut.code != beforeOut.code {
		t.Fatalf("audit exit changed: %d -> %d", beforeOut.code, afterOut.code)
	}
	if before.Totals["commits_linked"] != after.Totals["commits_linked"] {
		t.Fatalf("linked commits %d -> %d", before.Totals["commits_linked"], after.Totals["commits_linked"])
	}
	if linkedCount(before) != linkedCount(after) {
		t.Fatalf("audit linked/unlinked set changed:\nbefore %+v\nafter %+v", before.Commits, after.Commits)
	}

	afterEdges := implementsFromCommits(t, dbPath)
	if beforeEdges != afterEdges {
		t.Fatalf("implements edges from commits %d -> %d", beforeEdges, afterEdges)
	}

	link := run(t, "decision", "link", "--db", dbPath, "--relation", "implements", "--from", "commit:"+selUnlinkedSHA, "--to", "decision:keep-commits")
	if link.code != 0 {
		t.Fatalf("sdf decision link rejected a SHA known only from telemetry: %d %s", link.code, link.stderr)
	}
}

func startSelectiveServe(t *testing.T, dbPath string) (string, <-chan int) {
	t.Helper()
	httpAddr := freeLoopback(t)
	_, httpPort, err := net.SplitHostPort(httpAddr)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- cli.Main([]string{"serve", "--db", dbPath, "--port", httpPort})
	}()
	registerServeStop(done)
	t.Cleanup(func() { stopServe(t, done) })
	base := "http://" + httpAddr
	if err := waitForServe(base+"/health", done); err != nil {
		t.Fatal(err)
	}
	return base, done
}

func grokSessionLogs(home string) []byte {
	failOut := selFailHead + strings.Repeat("x", 5000) + selFailTail
	editPath := home + "/src/main.go"
	readPath := home + "/notes.txt"
	return grokLogsJSON([]map[string]any{
		{"name": "grok_code.user_prompt", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.user_prompt",
			"prompt": selPrompt, "user_prompt": selPrompt, "model": "grok-4.7",
		}},
		{"name": "grok_code.tool_decision", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_decision",
			"tool_name": "read_file", "tool_use_id": selReadID, "decision": "allow",
			"tool_input":      `{"target_file":"` + readPath + `"}`,
			"tool_parameters": `{"file_path":"` + readPath + `"}`,
		}},
		{"name": "grok_code.tool_result", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_result",
			"tool_name": "read_file", "tool_use_id": selReadID, "success": true, "outcome": "success",
			"tool_parameters": map[string]any{"file_path": readPath},
			"tool_output":     selReadOut,
		}},
		{"name": "grok_code.tool_result", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_result",
			"tool_name": "search_replace", "tool_use_id": selEditID, "success": true, "outcome": "success",
			"tool_parameters": map[string]any{
				"file_path": editPath, "old_string": selEditOld, "new_string": selEditNew, "content": selEditNew,
			},
		}},
		{"name": "grok_code.tool_decision", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_decision",
			"tool_name": "run_terminal_command", "tool_use_id": selPassID, "decision": "allow",
			"tool_input": selPassCmd, "tool_parameters": selPassCmd, "full_command": selPassCmd,
		}},
		{"name": "grok_code.tool_result", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_result",
			"tool_name": "run_terminal_command", "tool_use_id": selPassID, "success": true, "outcome": "success",
			"tool_input": selPassCmd, "tool_parameters": selPassCmd, "full_command": selPassCmd,
			"tool_output": selPassOut,
		}},
		{"name": "grok_code.tool_decision", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_decision",
			"tool_name": "run_terminal_command", "tool_use_id": selFailID, "decision": "allow",
			"tool_input": selFailCmd, "tool_parameters": selFailCmd, "full_command": selFailCmd,
		}},
		{"name": "grok_code.tool_result", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.tool_result",
			"tool_name": "run_terminal_command", "tool_use_id": selFailID, "success": false, "outcome": "error",
			"exit_code": 7, "tool_input": selFailCmd, "tool_parameters": selFailCmd, "full_command": selFailCmd,
			"tool_output": failOut,
		}},
		{"name": "grok_code.assistant_response", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.assistant_response",
			"response": selResponse, "response_text": selResponse,
		}},
		{"name": "grok_code.api_request", "attrs": map[string]any{
			"session.id": selSession, "event.name": "grok_code.api_request",
			"model": "grok-4.7", "input_tokens": 1200, "output_tokens": 80,
		}},
	})
}

func grokLogsJSON(events []map[string]any) []byte {
	records := make([]any, 0, len(events))
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).UnixNano()
	for i, ev := range events {
		attrs := ev["attrs"].(map[string]any)
		records = append(records, map[string]any{
			"timeUnixNano": fmt.Sprint(now + int64(i)*1_000_000),
			"eventName":    ev["name"],
			"body":         map[string]any{"stringValue": ev["name"]},
			"attributes":   otlpAttrs(attrs),
		})
	}
	payload := map[string]any{
		"resourceLogs": []any{map[string]any{
			"resource": map[string]any{"attributes": otlpAttrs(map[string]any{
				"service.name": "grok-cli", "sdf.fixture": "sample",
			})},
			"scopeLogs": []any{map[string]any{
				"scope":      map[string]any{"name": "ai.xai.grok_code"},
				"logRecords": records,
			}},
		}},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return b
}

func otlpAttrs(attrs map[string]any) []any {
	out := make([]any, 0, len(attrs))
	for k, v := range attrs {
		out = append(out, map[string]any{"key": k, "value": otlpValue(v)})
	}
	return out
}

func otlpValue(v any) map[string]any {
	switch t := v.(type) {
	case string:
		return map[string]any{"stringValue": t}
	case bool:
		return map[string]any{"boolValue": t}
	case int:
		return map[string]any{"intValue": fmt.Sprint(t)}
	case int64:
		return map[string]any{"intValue": fmt.Sprint(t)}
	case map[string]any:
		kvs := make([]any, 0, len(t))
		for k, x := range t {
			kvs = append(kvs, map[string]any{"key": k, "value": otlpValue(x)})
		}
		return map[string]any{"kvlistValue": map[string]any{"values": kvs}}
	default:
		return map[string]any{"stringValue": fmt.Sprint(t)}
	}
}

func ingestLogs(t *testing.T, dbPath string, body []byte) {
	t.Helper()
	recs, err := otlp.Decode("logs", body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Insert(recs); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func storeBlob(t *testing.T, dbPath string) string {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	var writeVal func(any)
	writeVal = func(v any) {
		switch val := v.(type) {
		case string:
			b.WriteString(val)
		case []any:
			for i, x := range val {
				if i > 0 {
					b.WriteByte(',')
				}
				writeVal(x)
			}
		case map[string]any:
			keys := make([]string, 0, len(val))
			for k := range val {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				b.WriteString(k)
				b.WriteByte('=')
				writeVal(val[k])
				b.WriteByte(';')
			}
		case nil:
		default:
			fmt.Fprint(&b, val)
		}
	}
	for _, rec := range rows {
		if rec.Name != nil {
			b.WriteString(*rec.Name)
			b.WriteByte('\n')
		}
		if rec.Body != nil {
			b.WriteString(*rec.Body)
			b.WriteByte('\n')
		}
		keys := make([]string, 0, len(rec.Attributes))
		for k := range rec.Attributes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString(k)
			b.WriteByte('=')
			writeVal(rec.Attributes[k])
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func writeRawContentStore(t *testing.T, dbPath string, bulky bool) {
	t.Helper()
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

	insert := func(name, session string, attrs map[string]any) {
		t.Helper()
		attrs["session.id"] = session
		attrs["event.name"] = name
		attrs["sdf.content"] = "kept"
		body, err := json.Marshal(attrs)
		if err != nil {
			t.Fatal(err)
		}
		resource, _ := json.Marshal(map[string]any{"service.name": "grok-cli"})
		if _, err := raw.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, time_unix_nano, attributes_json, resource_json, body)
			VALUES ('2026-12-09T12:00:00Z', 'logs', 'grok-cli', ?, ?, 1, ?, ?, ?)`,
			session, name, string(body), string(resource), name); err != nil {
			t.Fatal(err)
		}
	}

	insert("grok_code.user_prompt", selSession, map[string]any{"prompt": selPrompt, "user_prompt": selPrompt, "model": "grok-4.7"})
	insert("grok_code.assistant_response", selSession, map[string]any{"response": selResponse, "input_tokens": 1200, "output_tokens": 80})
	insert("grok_code.api_request", selSession, map[string]any{"model": "grok-4.7", "input_tokens": 1200, "output_tokens": 80})
	insert("grok_code.tool_result", selSession, map[string]any{
		"tool_name": "read_file", "tool_use_id": selReadID, "success": true,
		"tool_output": selReadOut, "tool_parameters": map[string]any{"file_path": "/tmp/notes.txt"},
	})
	n := 8
	if bulky {
		n = 80
	}
	payload := selReadOut + strings.Repeat("Z", 24*1024)
	for i := 0; i < n; i++ {
		insert("grok_code.tool_result", selSession, map[string]any{
			"tool_name": "read_file", "tool_use_id": fmt.Sprintf("bulk-%d", i), "success": true,
			"tool_output": payload,
		})
	}

	metricAttrs, _ := json.Marshal(map[string]any{
		"session.id": selSession, "model": "grok-4.7", "type": "input",
	})
	resource, _ := json.Marshal(map[string]any{"service.name": "grok-cli"})
	if _, err := raw.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, time_unix_nano, value, metric_unit, metric_temporality, metric_kind, attributes_json, resource_json)
		VALUES ('2026-12-09T12:00:00Z', 'metrics', 'grok-cli', ?, 'grok_code.token.usage', 2, 1200, '{token}', 'delta', 'sum', ?, ?)`,
		selSession, string(metricAttrs), string(resource)); err != nil {
		t.Fatal(err)
	}
	outAttrs, _ := json.Marshal(map[string]any{
		"session.id": selSession, "model": "grok-4.7", "type": "output",
	})
	if _, err := raw.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, time_unix_nano, value, metric_unit, metric_temporality, metric_kind, attributes_json, resource_json)
		VALUES ('2026-12-09T12:00:00Z', 'metrics', 'grok-cli', ?, 'grok_code.token.usage', 3, 80, '{token}', 'delta', 'sum', ?, ?)`,
		selSession, string(outAttrs), string(resource)); err != nil {
		t.Fatal(err)
	}
}

func writeCommitStore(t *testing.T, dbPath string) {
	t.Helper()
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
	insert := func(service, session, name string, attrs map[string]any) {
		t.Helper()
		body, err := json.Marshal(attrs)
		if err != nil {
			t.Fatal(err)
		}
		resource, _ := json.Marshal(map[string]any{"service.name": service})
		if _, err := raw.Exec(`INSERT INTO records (received_at, signal, service_name, session_id, name, time_unix_nano, attributes_json, resource_json, body)
			VALUES ('2026-12-09T12:00:00Z', 'logs', ?, ?, ?, 1, ?, ?, ?)`,
			service, session, name, string(body), string(resource), name); err != nil {
			t.Fatal(err)
		}
	}
	insert("claude-code", "sess-commit", "claude_code.tool_result", map[string]any{
		"event.name": "tool_result", "session.id": "sess-commit", "tool_name": "Bash", "success": "true",
		"tool_parameters": `{"bash_command":"git commit -m selective","git_commit_id":"` + selCommitSHA + `"}`,
		"sdf.content":     "kept",
	})
	insert("claude-code", "sess-commit", "claude_code.tool_result", map[string]any{
		"event.name": "tool_result", "session.id": "sess-commit", "tool_name": "Bash", "success": "true",
		"sdf.git_commit_id": selLinkedSHA,
	})
	insert("claude-code", "sess-commit", "claude_code.tool_result", map[string]any{
		"event.name": "tool_result", "session.id": "sess-commit", "tool_name": "Bash", "success": "true",
		"tool_parameters": map[string]any{"git_commit_id": selUnlinkedSHA, "bash_command": "git commit -m other"},
		"sdf.content":     "kept",
	})
	insert("sdf", selSession, "sdf.git.commit", map[string]any{
		"event.name": "sdf.git.commit", "session.id": selSession, "vcs.ref.head.revision": selHookSHA,
		"sdf.git.agent": "grok", "sdf.git.repo": "/tmp/repo", "sdf.git.branch": "main",
	})
}

func summaryTotals(t *testing.T, dbPath string) string {
	t.Helper()
	out := run(t, "summary", "--db", dbPath, "--json", "--prices", "bundled")
	if out.code != 0 {
		t.Fatalf("summary: %d %s", out.code, out.stderr)
	}
	var report struct {
		Sessions []struct {
			SessionID       string         `json:"session_id"`
			Tokens          map[string]any `json:"tokens"`
			CostUSD         *float64       `json:"cost_usd"`
			ComputedCostUSD any            `json:"computed_cost_usd"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(out.stdout), &report); err != nil {
		t.Fatalf("summary json: %v\n%s", err, out.stdout)
	}
	b, err := json.Marshal(report.Sessions)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func backupBesideStore(before, after []string, dbName string) bool {
	seen := map[string]bool{}
	for _, n := range before {
		seen[n] = true
	}
	for _, n := range after {
		if seen[n] {
			continue
		}
		if n == dbName+"-wal" || n == dbName+"-shm" || n == dbName+"-journal" {
			continue
		}
		if strings.HasPrefix(n, dbName) || strings.Contains(n, "bak") || strings.Contains(n, "backup") {
			return true
		}
	}
	return false
}

func hasTwoSizes(s string) bool {
	n := 0
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		if len(f) >= 3 {
			n++
		}
	}
	return n >= 2
}

func implementsFromCommits(t *testing.T, dbPath string) int {
	t.Helper()
	db := openStore(t, dbPath)
	defer db.Close()
	edges, err := db.LoadDecisionEdges()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range edges {
		if e.Relation == "implements" && e.FromKind == "commit" {
			n++
		}
	}
	return n
}

func linkedCount(doc auditDoc) string {
	var b strings.Builder
	for _, c := range doc.Commits {
		fmt.Fprintf(&b, "%v:%v;", c["sha"], c["linked"])
	}
	return b.String()
}

func assertSelectiveAlwaysOn(t *testing.T, label string, out result) {
	t.Helper()
	text := strings.TrimSpace(out.stdout + out.stderr)
	if out.code != 2 {
		t.Fatalf("%s: exit %d, want 2; output %q", label, out.code, text)
	}
	lines := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("%s: want one line, got %d: %q", label, lines, text)
	}
	low := strings.ToLower(text)
	if !strings.Contains(low, "selective storage") || !strings.Contains(low, "always on") {
		t.Fatalf("%s: message does not say selective storage is always on: %q", label, text)
	}
}

func runUntilExit(t *testing.T, timeout time.Duration, args ...string) result {
	t.Helper()
	requireIsolatedLedger(t)
	oldOut, oldErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = outW, errW
	var stdout, stderr bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&stdout, outR) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&stderr, errR) }()
	done := make(chan int, 1)
	go func() { done <- cli.Main(args) }()
	var code int
	select {
	case code = <-done:
	case <-time.After(timeout):
		proc, err := os.FindProcess(os.Getpid())
		if err == nil {
			_ = proc.Signal(syscall.SIGTERM)
		}
		select {
		case code = <-done:
		case <-time.After(5 * time.Second):
			code = -1
		}
		_ = outW.Close()
		_ = errW.Close()
		os.Stdout, os.Stderr = oldOut, oldErr
		wg.Wait()
		t.Fatalf("%v started instead of exiting 2; stdout %q stderr %q code %d", args, stdout.String(), stderr.String(), code)
	}
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	wg.Wait()
	return result{code, stdout.String(), stderr.String()}
}

func runServerUntilExit(t *testing.T, timeout time.Duration, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- sdfserver.Run(args, &stdout, &stderr) }()
	select {
	case code := <-done:
		return result{code, stdout.String(), stderr.String()}
	case <-time.After(timeout):
		proc, err := os.FindProcess(os.Getpid())
		if err == nil {
			_ = proc.Signal(syscall.SIGTERM)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		t.Fatalf("sdf-server %v started instead of exiting 2; stdout %q stderr %q", args, stdout.String(), stderr.String())
	}
	return result{}
}
