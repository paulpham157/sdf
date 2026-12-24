package cli_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/sdfserver"
	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

const (
	reasonSession     = "session-grok-reason-a"
	reasonFirst       = "**Plan**\n\nfirst reasoning block"
	reasonSecond      = "**Check**\n\nsecond reasoning block"
	reasonEmpty       = ""
	reasonCap         = 16 << 10
	reasonSecret      = "sk-ReasoningFakeToken0123456789abcd"
	reasonReadOut     = "READ_FILE_OUTPUT_MARKER notes.txt body that sdf must not keep"
	reasonPrompt      = "Keep this prompt while dropping the read output."
	reasonAssistant   = "assistant text that is not a reasoning block"
	reasonSkipSession = "session-grok-reason-bad"
)

func TestGrokSessionSQLiteStoresReasoningInRowidOrder(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	plantReasoningSession(t, home, reasonSession, [][]byte{
		[]byte("not-json-blob"),
		[]byte{},
		grokReasoningMessage(reasonFirst),
		grokReasoningMessage(reasonEmpty),
		grokReasoningMessage(reasonSecond),
	})
	_, done := startServeArgs(t, "--db", dbPath)
	rows := waitForReasoning(t, dbPath, 2)
	stopServe(t, done)

	if len(rows) != 2 {
		t.Fatalf("sdf.session.reasoning rows %d, want 2 (empty block skipped): %+v", len(rows), rows)
	}
	if got := reasoningText(rows[0]); got != reasonFirst {
		t.Fatalf("first reasoning %q, want %q (cursorDiskKV rowid order)", got, reasonFirst)
	}
	if got := reasoningText(rows[1]); got != reasonSecond {
		t.Fatalf("second reasoning %q, want %q (cursorDiskKV rowid order)", got, reasonSecond)
	}
	for _, row := range rows {
		if row.SessionID == nil || *row.SessionID != reasonSession {
			t.Fatalf("session.id %v, want %s", row.SessionID, reasonSession)
		}
		if row.Name == nil || *row.Name != "sdf.session.reasoning" {
			t.Fatalf("name %v", row.Name)
		}
		if row.Signal != "logs" {
			t.Fatalf("signal %q, want logs", row.Signal)
		}
		if strings.Contains(reasoningText(row), reasonAssistant) {
			t.Fatalf("stored assistant text: %+v", row)
		}
		if row.DedupKey == nil || *row.DedupKey == "" {
			t.Fatalf("missing dedup_key: %+v", row)
		}
	}
}

func TestGrokSessionSQLiteRereadStoresNoNewRows(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	plantReasoningSession(t, home, reasonSession, [][]byte{
		grokReasoningMessage(reasonFirst),
		grokReasoningMessage(reasonEmpty),
		grokReasoningMessage(reasonSecond),
	})
	_, done := startServeArgs(t, "--db", dbPath)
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

func TestGrokReasoningIsCappedAndSecretRedacted(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	long := reasonSecret + " " + strings.Repeat("r", reasonCap+64)
	plantReasoningSession(t, home, reasonSession, [][]byte{
		grokReasoningMessage(long),
	})
	_, done := startServeArgs(t, "--db", dbPath)
	rows := waitForReasoning(t, dbPath, 1)
	stopServe(t, done)
	if len(rows) != 1 {
		t.Fatalf("rows %d, want 1", len(rows))
	}
	got := reasoningText(rows[0])
	if len(got) != reasonCap {
		t.Fatalf("reasoning length %d, want %d", len(got), reasonCap)
	}
	if strings.Contains(got, reasonSecret) {
		t.Fatal("secret-shaped token was stored in reasoning")
	}
	if !strings.Contains(got, "<REDACTED>") {
		t.Fatal("reasoning did not store the secret-shaped token as <REDACTED>")
	}
}

func TestBadGrokSessionSQLiteIsSkippedAndServeKeepsRunning(t *testing.T) {
	cases := []struct {
		name  string
		plant func(t *testing.T, path string)
	}{
		{"locked", plantLockedSessionSQLite},
		{"truncated", plantTruncatedSessionSQLite},
		{"unknown", plantUnknownSessionSQLite},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, dbPath := isolateReasonHome(t)
			dir := grokSessionDir(home, reasonSkipSession)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeSessionMeta(t, dir, reasonSkipSession)
			sqlitePath := filepath.Join(dir, "session.sqlite")
			tc.plant(t, sqlitePath)
			plantReasoningSession(t, home, reasonSession, [][]byte{
				grokReasoningMessage(reasonFirst),
			})

			base, logs, stop := startServeProc(t, home, dbPath)
			defer stop()
			rows := waitForReasoning(t, dbPath, 1)
			if reasoningText(rows[0]) != reasonFirst {
				t.Fatalf("good session was not stored: %+v", rows)
			}
			if got := getFresh(t, base+"/health"); got != http.StatusOK {
				t.Fatalf("health %d after a %s session.sqlite", got, tc.name)
			}
			deadline := time.Now().Add(3 * time.Second)
			var logText string
			for time.Now().Before(deadline) {
				logText = logs.String()
				if skipLogLines(logText, sqlitePath) >= 1 {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if n := skipLogLines(logText, sqlitePath); n != 1 {
				t.Fatalf("%s session.sqlite skip log lines %d, want 1:\n%s", tc.name, n, logText)
			}
			if got := getFresh(t, base+"/health"); got != http.StatusOK {
				t.Fatalf("receiver stopped after skipping a %s session.sqlite", tc.name)
			}
			for _, row := range loadReasoning(t, dbPath) {
				if row.SessionID != nil && *row.SessionID == reasonSkipSession {
					t.Fatalf("stored reasoning from a %s session.sqlite: %+v", tc.name, row)
				}
			}
		})
	}
}

func TestIngestSessionReadsCopiedFolderAndIsIdempotent(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	src := grokSessionDir(home, reasonSession)
	plantReasoningSession(t, home, reasonSession, [][]byte{
		grokReasoningMessage(reasonFirst),
		grokReasoningMessage(reasonEmpty),
		grokReasoningMessage(reasonSecond),
	})
	copied := filepath.Join(t.TempDir(), "copied-session")
	copySessionDir(t, src, copied)

	t.Setenv("SDF_DB", dbPath)
	first := run(t, "ingest-session", "--path", copied, "--db", dbPath)
	if first.code != 0 {
		t.Fatalf("sdf ingest-session --path DIR: %d stdout %q stderr %q", first.code, first.stdout, first.stderr)
	}
	rows := loadReasoning(t, dbPath)
	if len(rows) != 2 {
		t.Fatalf("ingest-session stored %d reasoning rows, want 2: %+v", len(rows), rows)
	}
	if reasoningText(rows[0]) != reasonFirst || reasoningText(rows[1]) != reasonSecond {
		t.Fatalf("ingest-session order %+v %+v", reasoningText(rows[0]), reasoningText(rows[1]))
	}
	if rows[0].SessionID == nil || *rows[0].SessionID != reasonSession {
		t.Fatalf("session.id %v", rows[0].SessionID)
	}

	second := run(t, "ingest-session", "--path", copied, "--db", dbPath)
	if second.code != 0 {
		t.Fatalf("second ingest-session: %d %q %q", second.code, second.stdout, second.stderr)
	}
	again := loadReasoning(t, dbPath)
	if len(again) != 2 {
		t.Fatalf("second ingest-session stored %d rows, want 2", len(again))
	}
}

func TestReasoningKeepsSelectiveStorageDrops(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	plantReasoningSession(t, home, reasonSession, [][]byte{
		grokReasoningMessage(reasonFirst),
	})
	base, done := startSelectiveServe(t, dbPath)
	waitForReasoning(t, dbPath, 1)
	body := grokLogsJSON([]map[string]any{
		{"name": "grok_code.user_prompt", "attrs": map[string]any{
			"session.id": reasonSession, "event.name": "grok_code.user_prompt",
			"prompt": reasonPrompt, "user_prompt": reasonPrompt,
		}},
		{"name": "grok_code.tool_result", "attrs": map[string]any{
			"session.id": reasonSession, "event.name": "grok_code.tool_result",
			"tool_name": "read_file", "tool_use_id": "call-read-reason", "success": true, "outcome": "success",
			"tool_output": reasonReadOut,
		}},
	})
	post := postOTLP(t, base+"/v1/logs", "", body)
	if post.statusCode != 200 {
		t.Fatalf("POST logs: %d %s", post.statusCode, post.body)
	}
	stopServe(t, done)

	blob := storeBlob(t, dbPath)
	if !strings.Contains(blob, reasonFirst) {
		t.Fatal("reasoning text was dropped")
	}
	if !strings.Contains(blob, reasonPrompt) {
		t.Fatal("selective storage dropped the kept prompt")
	}
	if strings.Contains(blob, reasonReadOut) {
		t.Fatal("selective storage kept read_file output on a session that also stored reasoning")
	}
}

func TestSessionReadingDefaultsOnForPathWrites(t *testing.T) {
	home, dbPath := isolateReasonHome(t)
	plantSessionFiles(t, home)
	_, done := startServeArgs(t, "--db", dbPath)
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
	var sawClaude, sawGrok bool
	for _, row := range rows {
		if row.Path != "receiver.go" {
			continue
		}
		if row.Agent == "claude-code" && row.SessionID == "session-claude-a" {
			sawClaude = true
		}
		if row.Agent == "grok" && row.SessionID == "session-grok-a" {
			sawGrok = true
		}
	}
	if !sawClaude || !sawGrok {
		t.Fatalf("path_writes with no option: claude=%v grok=%v rows=%+v", sawClaude, sawGrok, rows)
	}
}

func TestDeprecatedReadSessionsStaysOn(t *testing.T) {
	t.Run("flag", func(t *testing.T) {
		home, dbPath := isolateReasonHome(t)
		plantSessionFiles(t, home)
		base, logs, stop := startServeProc(t, home, dbPath, "--read-sessions=0")
		defer stop()
		waitForPathWrite(t, dbPath, "receiver.go")
		assertOneDeprecation(t, logs.String(), "--read-sessions")
		if got := getFresh(t, base+"/health"); got != http.StatusOK {
			t.Fatalf("health %d", got)
		}
	})
	t.Run("env", func(t *testing.T) {
		home, dbPath := isolateReasonHome(t)
		plantSessionFiles(t, home)
		t.Setenv("SDF_READ_SESSIONS", "0")
		base, logs, stop := startServeProc(t, home, dbPath)
		defer stop()
		waitForPathWrite(t, dbPath, "receiver.go")
		assertOneDeprecation(t, logs.String(), "SDF_READ_SESSIONS")
		if got := getFresh(t, base+"/health"); got != http.StatusOK {
			t.Fatalf("health %d", got)
		}
	})
	t.Run("serve.json", func(t *testing.T) {
		home, dbPath := isolateReasonHome(t)
		plantSessionFiles(t, home)
		cfgDir := filepath.Join(home, ".sdf", "config")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := "{\n  \"host\": \"127.0.0.1\",\n  \"read_sessions\": false,\n  \"db\": " + jsonString(dbPath) + "\n}\n"
		if err := os.WriteFile(filepath.Join(cfgDir, "serve.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		bin := daemonBinary(t)
		httpPort := freePort(t)
		env := append(os.Environ(), "HOME="+home, "SDF_READ_SESSIONS=")
		start := exec.Command(bin, "start", "--port", httpPort)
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
		logBody, _ := os.ReadFile(filepath.Join(home, ".sdf", "log", "sdf.log"))
		assertOneDeprecation(t, string(out)+string(logBody), "read_sessions")
		resp, err := http.Get("http://127.0.0.1:" + httpPort + "/health")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("health %d", resp.StatusCode)
		}
	})
}

func TestServeHelpOmitsReadSessions(t *testing.T) {
	out := run(t, "serve", "--help")
	if out.code != 0 {
		t.Fatalf("sdf serve --help: %d %s", out.code, out.stderr)
	}
	if strings.Contains(out.stdout, "--read-sessions") || strings.Contains(out.stdout, "SDF_READ_SESSIONS") {
		t.Fatalf("sdf serve --help still lists the read-sessions option:\n%s", out.stdout)
	}
	start := run(t, "start", "--help")
	if start.code != 0 {
		t.Fatalf("sdf start --help: %d %s", start.code, start.stderr)
	}
	if strings.Contains(start.stdout, "read-sessions") {
		t.Fatalf("sdf start --help still lists read-sessions:\n%s", start.stdout)
	}
	var stdout, stderr bytes.Buffer
	code := sdfserver.Run([]string{"--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sdf-server --help: %d %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "--read-sessions") {
		t.Fatalf("sdf-server --help still lists --read-sessions:\n%s", stdout.String())
	}
}

func TestStartDoesNotWriteReadSessionsIntoDaemonArgs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_READ_SESSIONS", "")
	bin := daemonBinary(t)
	httpPort := freePort(t)
	dbPath := filepath.Join(home, "telemetry.sqlite")
	env := append(os.Environ(), "HOME="+home)
	start := exec.Command(bin, "start", "--port", httpPort, "--db", dbPath, "--read-sessions")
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
	pidBody, err := os.ReadFile(filepath.Join(home, ".sdf", "sdf.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(pidBody))
	cmdline, err := exec.Command("ps", "-p", pid, "-o", "args=").Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	args := strings.TrimSpace(string(cmdline))
	if !strings.Contains(args, "__daemon") {
		t.Fatalf("pid %s is not the daemon: %s", pid, args)
	}
	if strings.Contains(args, "--read-sessions") {
		t.Fatalf("sdf start wrote --read-sessions into daemon args: %s", args)
	}
}

func isolateReasonHome(t *testing.T) (home, dbPath string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_READ_SESSIONS", "")
	t.Setenv("SDF_STORE_CONTENT", "")
	dbPath = filepath.Join(t.TempDir(), "telemetry.sqlite")
	return home, dbPath
}

func grokSessionDir(home, sessionID string) string {
	return filepath.Join(home, ".grok", "agent-host", "sessions", sessionID)
}

func plantReasoningSession(t *testing.T, home, sessionID string, values [][]byte) {
	t.Helper()
	dir := grokSessionDir(home, sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSessionMeta(t, dir, sessionID)
	writeSessionSQLite(t, filepath.Join(dir, "session.sqlite"), values)
}

func writeSessionMeta(t *testing.T, dir, sessionID string) {
	t.Helper()
	body := fmt.Sprintf("{\"schemaVersion\":1,\"sessionId\":%s}\n", jsonString(sessionID))
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeSessionSQLite(t *testing.T, path string, values [][]byte) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`,
		`CREATE TABLE cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for i, value := range values {
		sum := sha256.Sum256(append(append([]byte{}, value...), byte(i)))
		key := "agentKv:blob:" + hex.EncodeToString(sum[:])
		if _, err := db.Exec(`INSERT INTO cursorDiskKV(key, value) VALUES (?, ?)`, key, value); err != nil {
			t.Fatal(err)
		}
	}
}

func grokReasoningMessage(text string) []byte {
	body, err := json.Marshal(map[string]any{
		"role": "assistant",
		"id":   "1",
		"content": []any{
			map[string]any{"type": "reasoning", "text": text, "providerOptions": map[string]any{}},
			map[string]any{"type": "text", "text": reasonAssistant},
		},
		"providerOptions": map[string]any{},
	})
	if err != nil {
		panic(err)
	}
	return body
}

func plantLockedSessionSQLite(t *testing.T, path string) {
	t.Helper()
	writeSessionSQLite(t, path, [][]byte{grokReasoningMessage("locked reasoning must not be stored")})
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA locking_mode=EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`ROLLBACK`)
		_ = db.Close()
	})
}

func plantTruncatedSessionSQLite(t *testing.T, path string) {
	t.Helper()
	writeSessionSQLite(t, path, [][]byte{grokReasoningMessage("truncated reasoning must not be stored")})
	if err := os.Truncate(path, 64); err != nil {
		t.Fatal(err)
	}
}

func plantUnknownSessionSQLite(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE other (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
}

func waitForReasoning(t *testing.T, dbPath string, n int) []record.Record {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last []record.Record
	for time.Now().Before(deadline) {
		last = loadReasoning(t, dbPath)
		if len(last) >= n {
			return last
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d sdf.session.reasoning records, got %d", n, len(last))
	return nil
}

func loadReasoning(t *testing.T, dbPath string) []record.Record {
	t.Helper()
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	db, err := store.Open(dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []record.Record
	for _, row := range rows {
		if row.Name != nil && *row.Name == "sdf.session.reasoning" {
			out = append(out, row)
		}
	}
	return out
}

func reasoningText(row record.Record) string {
	if row.Attributes == nil {
		return ""
	}
	s, _ := row.Attributes["reasoning"].(string)
	return s
}

type serveProcLogs struct {
	stdout *syncBuffer
	stderr *syncBuffer
}

func (l serveProcLogs) String() string {
	return l.stdout.String() + l.stderr.String()
}

func startServeProc(t *testing.T, home, dbPath string, extra ...string) (string, serveProcLogs, func()) {
	t.Helper()
	bin := daemonBinary(t)
	addr := freeLoopback(t)
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"serve", "--db", dbPath, "--port", port}
	args = append(args, extra...)
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "HOME="+home)
	var stdout, stderr syncBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	logs := serveProcLogs{stdout: &stdout, stderr: &stderr}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	stop := func() {
		select {
		case <-done:
			return
		default:
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	t.Cleanup(stop)
	base := "http://" + addr
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(base + "/health")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base, logs, stop
			}
		}
		select {
		case <-done:
			t.Fatalf("serve exited before health: stdout %q stderr %q", stdout.String(), stderr.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	t.Fatalf("serve not ready: stdout %q stderr %q", stdout.String(), stderr.String())
	return "", serveProcLogs{}, nil
}

func skipLogLines(logText, sqlitePath string) int {
	n := 0
	for _, line := range strings.Split(logText, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.Contains(line, sqlitePath) || strings.Contains(line, reasonSkipSession) || strings.Contains(line, "session.sqlite") || (strings.Contains(line, "session files") && (strings.Contains(strings.ToLower(line), "skip") || strings.Contains(line, reasonSkipSession))) {
			n++
		}
	}
	return n
}

func assertOneDeprecation(t *testing.T, text, needle string) {
	t.Helper()
	n := 0
	for _, line := range strings.Split(text, "\n") {
		low := strings.ToLower(line)
		if strings.Contains(low, "deprecat") && (strings.Contains(line, needle) || strings.Contains(low, "read-sessions") || strings.Contains(low, "read_sessions")) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want one deprecation line mentioning %s, got %d:\n%s", needle, n, text)
	}
}

func copySessionDir(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		body, err := os.ReadFile(filepath.Join(src, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, entry.Name()), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
