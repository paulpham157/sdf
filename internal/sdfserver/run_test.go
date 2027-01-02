package sdfserver

import (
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
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"

	_ "modernc.org/sqlite"
)

const (
	sdfServerReasonSession = "session-grok-reason-sdfserver"
	sdfServerReasonFirst   = "**Plan**\n\nfirst reasoning block"
	sdfServerReasonSecond  = "**Check**\n\nsecond reasoning block"
	sdfServerAssistant     = "assistant text that is not a reasoning block"
	sdfServerDeprecation   = "sdf-server: --read-sessions, SDF_READ_SESSIONS, and read_sessions are deprecated and ignored; session reading stays on"
)

func TestSDFServerReadSessionsZeroStillStoresReasoning(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, ".sdf", "data", "sdf-telemetry.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}

	bin := sdfServerBinary(t)
	create := exec.Command(filepath.Join(filepath.Dir(bin), "sdf"), "token", "create", "--kind", "u", "--user", "tester")
	create.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "SDF_DB=")
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("sdf token create: %v\n%s", err, out)
	}
	httpPort := freeSDFServerPort(t)
	grpcPort := freeSDFServerPort(t)
	cmd := exec.Command(bin,
		"--read-sessions=0",
		"--db", dbPath,
		"--port", httpPort,
		"--grpc-port", grpcPort,
		"--no-ui",
	)
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"USERPROFILE="+home,
		"SDF_READ_SESSIONS=",
		"SDF_STORE_CONTENT=",
	)
	var stdout, stderr lockedBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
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

	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://127.0.0.1:" + httpPort + "/health")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		select {
		case <-done:
			t.Fatalf("sdf-server exited before health: stdout %q stderr %q", stdout.String(), stderr.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("sdf-server not ready: stdout %q stderr %q", stdout.String(), stderr.String())
	}
	plantSDFServerReasoningSession(t, home, sdfServerReasonSession, [][]byte{
		grokSDFServerReasoningMessage(sdfServerReasonFirst),
		grokSDFServerReasoningMessage(sdfServerReasonSecond),
	})

	rows := waitForSDFServerReasoning(t, dbPath, 2, done, &stdout, &stderr)
	stop()

	if len(rows) != 2 {
		t.Fatalf("sdf.session.reasoning rows %d, want 2: %+v\nstdout %q\nstderr %q", len(rows), rows, stdout.String(), stderr.String())
	}
	if got := sdfServerReasoningText(rows[0]); got != sdfServerReasonFirst {
		t.Fatalf("first reasoning %q, want %q", got, sdfServerReasonFirst)
	}
	if got := sdfServerReasoningText(rows[1]); got != sdfServerReasonSecond {
		t.Fatalf("second reasoning %q, want %q", got, sdfServerReasonSecond)
	}

	logText := stdout.String() + stderr.String()
	n := 0
	for _, line := range strings.Split(logText, "\n") {
		if strings.TrimSpace(line) == sdfServerDeprecation {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want exactly one deprecation line %q, got %d:\n%s", sdfServerDeprecation, n, logText)
	}
}

func plantSDFServerReasoningSession(t *testing.T, home, sessionID string, values [][]byte) {
	t.Helper()
	dir := filepath.Join(home, ".grok", "agent-host", "sessions", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("{\"schemaVersion\":1,\"sessionId\":%s}\n", jsonString(sessionID))
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSDFServerSessionSQLite(t, filepath.Join(dir, "session.sqlite"), values)
}

func jsonString(s string) string {
	body, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(body)
}

func writeSDFServerSessionSQLite(t *testing.T, path string, values [][]byte) {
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

func grokSDFServerReasoningMessage(text string) []byte {
	body, err := json.Marshal(map[string]any{
		"role": "assistant",
		"id":   "1",
		"content": []any{
			map[string]any{"type": "reasoning", "text": text, "providerOptions": map[string]any{}},
			map[string]any{"type": "text", "text": sdfServerAssistant},
		},
		"providerOptions": map[string]any{},
	})
	if err != nil {
		panic(err)
	}
	return body
}

func waitForSDFServerReasoning(t *testing.T, dbPath string, n int, done <-chan struct{}, stdout, stderr *lockedBuffer) []record.Record {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last []record.Record
	for time.Now().Before(deadline) {
		last = loadSDFServerReasoning(t, dbPath)
		if len(last) >= n {
			return last
		}
		select {
		case <-done:
			t.Fatalf("sdf-server exited before %d reasoning rows, got %d: stdout %q stderr %q", n, len(last), stdout.String(), stderr.String())
		default:
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d sdf.session.reasoning records, got %d: stdout %q stderr %q", n, len(last), stdout.String(), stderr.String())
	return nil
}

func loadSDFServerReasoning(t *testing.T, dbPath string) []record.Record {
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

func sdfServerReasoningText(row record.Record) string {
	if row.Attributes == nil {
		return ""
	}
	s, _ := row.Attributes["reasoning"].(string)
	return s
}

func sdfServerBinary(t *testing.T) string {
	t.Helper()
	root, err := sdfServerModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "sdf-server")
	cmd := exec.Command("go", "build", "-o", filepath.Dir(bin)+string(os.PathSeparator), "./cmd/sdf-server", "./cmd/sdf")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build sdf-server: %v\n%s", err, out)
	}
	return bin
}

func sdfServerModuleRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}

func freeSDFServerPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
