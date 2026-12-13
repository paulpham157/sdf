package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/ledger"
)

func TestReportUsage(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"report"}, "--task is required"},
		{[]string{"report", "--task"}, "--task requires a value"},
		{[]string{"report", "--task="}, "--task requires a value"},
		{[]string{"report", "--task", "fixture-a", "--format"}, "--format requires a value"},
		{[]string{"report", "--task", "fixture-a", "--format", "xml"}, "--format must be md or json"},
		{[]string{"report", "--task", "a/b"}, "invalid id"},
		{[]string{"report", "--task", "fixture-a", "--ledger"}, "--ledger requires a value"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			out := run(t, tc.args...)
			if out.code != 2 || !strings.Contains(out.stderr, tc.want) || out.stdout != "" {
				t.Fatalf("code %d\nstdout %q\nstderr %q", out.code, out.stdout, out.stderr)
			}
		})
	}
}

func TestReportHelp(t *testing.T) {
	out := run(t, "report", "--help")
	if out.code != 0 || !strings.HasPrefix(out.stdout, "usage: sdf report --task ID") || !strings.Contains(out.stdout, "no attempt is recorded") {
		t.Fatalf("%d\n%s%s", out.code, out.stdout, out.stderr)
	}
}

func TestReportNoAttemptAndNoVerdict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	appendKind := func(kind, id, payload string) {
		t.Helper()
		p := []byte(payload)
		if _, err := l.Append(context.Background(), ledger.Kind(kind), id, p, ledger.PayloadHash(ledger.Kind(kind), p)); err != nil {
			t.Fatal(err)
		}
	}
	appendKind("sdf.task/v1", "fixture-d", `{"schema":"sdf.task/v1","id":"fixture-d","title":"Declare only","criteria":[{"name":"unit"}]}`)
	appendKind("sdf.task/v1", "fixture-c", `{"schema":"sdf.task/v1","id":"fixture-c","title":"Record the run","criteria":[{"name":"unit"}]}`)
	appendKind("sdf.evidence/v1", "attempt-c.01.criterion", `{"schema":"sdf.evidence/v1","id":"attempt-c.01.criterion","verification_id":"attempt-c","task_id":"fixture-c","kind":"criterion"}`)

	none := run(t, "report", "--task", "fixture-d", "--ledger", path)
	if none.code != 0 || !strings.Contains(none.stdout, "no attempt is recorded for this task") || strings.HasPrefix(strings.TrimSpace(none.stdout), "{") {
		t.Fatalf("md no attempt: %d\n%s%s", none.code, none.stdout, none.stderr)
	}
	open := run(t, "report", "--task", "fixture-c", "--ledger", path, "--format", "json")
	if open.code != 0 || !strings.Contains(open.stdout, "attempt attempt-c has no verdict") || !strings.Contains(open.stdout, `"seq": 3`) {
		t.Fatalf("json no verdict: %d\n%s%s", open.code, open.stdout, open.stderr)
	}
	missing := run(t, "report", "--task", "missing", "--ledger", path)
	if missing.code != 1 || !strings.Contains(missing.stderr, `task "missing" is not in the ledger`) || missing.stdout != "" {
		t.Fatalf("missing: %d\n%s%s", missing.code, missing.stdout, missing.stderr)
	}
}

func TestReportPrintsCostBasisAndUnknown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	appendKind := func(kind, id, payload string) {
		t.Helper()
		p := []byte(payload)
		if _, err := l.Append(context.Background(), ledger.Kind(kind), id, p, ledger.PayloadHash(ledger.Kind(kind), p)); err != nil {
			t.Fatal(err)
		}
	}
	appendKind("sdf.task/v1", "fixture-cost", `{"id":"fixture-cost"}`)
	appendKind("sdf.evidence/v1", "ev-cost", `{"task_id":"fixture-cost","verification_id":"attempt-cost","agent_reported":"9"}`)
	appendKind("sdf.verdict/v1", "attempt-cost", `{"task_id":"fixture-cost","cost":{"usd":"1.00","basis":"computed"},"acceptance":{"by":"henry"},"computed":"1.00"}`)
	appendKind("sdf.task/v1", "fixture-bare", `{"id":"fixture-bare"}`)
	appendKind("sdf.verdict/v1", "attempt-bare", `{"task_id":"fixture-bare","status":"PASS"}`)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	with := run(t, "report", "--task", "fixture-cost", "--ledger", path)
	if with.code != 0 || with.stderr != "" ||
		!strings.Contains(with.stdout, "basis: computed (seq 3)") ||
		!strings.Contains(with.stdout, "usd: 1.00 (seq 3)") ||
		!strings.Contains(with.stdout, "by: henry (seq 3)") ||
		!strings.Contains(with.stdout, "agent_reported: 9 (seq 2)") ||
		!strings.Contains(with.stdout, "computed: 1.00 (seq 3)") {
		t.Fatalf("cost report: %d\nstderr %q\n%s", with.code, with.stderr, with.stdout)
	}
	bare := run(t, "report", "--task", "fixture-bare", "--ledger", path)
	if bare.code != 0 || bare.stderr != "" ||
		!strings.Contains(bare.stdout, "basis: unknown (seq 5)") ||
		!strings.Contains(bare.stdout, "usd: unknown (seq 5)") ||
		strings.Contains(bare.stdout, "fixture-cost") {
		t.Fatalf("bare report: %d\nstderr %q\n%s", bare.code, bare.stderr, bare.stdout)
	}
}

func TestReportMarkdownMatchesGolden(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := canonReport(t, reportTask("fixture-d", "Declare only"))
	if _, err := l.Append(context.Background(), "sdf.task/v1", "fixture-d", payload, ledger.PayloadHash("sdf.task/v1", payload)); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	out := run(t, "report", "--task", "fixture-d", "--ledger", path)
	want, err := os.ReadFile(filepath.Join("..", "report", "testdata", "D.md"))
	if err != nil {
		t.Fatal(err)
	}
	if out.code != 0 || out.stderr != "" || out.stdout != string(want) {
		t.Fatalf("code %d\nstderr %q\n--- got ---\n%s\n--- want ---\n%s", out.code, out.stderr, out.stdout, want)
	}
}

func TestReportBrokenChainExitsOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"id":"task-1","title":"T"}`)
	if _, err := l.Append(context.Background(), "sdf.task/v1", "task-1", payload, ledger.PayloadHash("sdf.task/v1", payload)); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE ledger_entries SET payload = '{"id":"task-1","title":"forged"}' WHERE id = 'task-1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	out := run(t, "report", "--task", "task-1", "--ledger", path)
	if out.code != 1 || out.stdout != "" || !strings.Contains(out.stderr, "ledger broken") {
		t.Fatalf("%d\nstdout %q\nstderr %q", out.code, out.stdout, out.stderr)
	}
}

func TestReportExitThreeWhenItCannotRead(t *testing.T) {
	dir := t.TempDir()
	out := run(t, "report", "--task", "fixture-a", "--ledger", dir)
	if out.code != 3 || out.stdout != "" || out.stderr == "" {
		t.Fatalf("directory: %d %q %q", out.code, out.stdout, out.stderr)
	}
	if os.Geteuid() == 0 {
		return
	}
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"id":"fixture-a"}`)
	if _, err := l.Append(context.Background(), "sdf.task/v1", "fixture-a", payload, ledger.PayloadHash("sdf.task/v1", payload)); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	denied := run(t, "report", "--task", "fixture-a", "--ledger", path)
	if denied.code != 3 || denied.stdout != "" || denied.stderr == "" {
		t.Fatalf("unreadable: %d %q %q", denied.code, denied.stdout, denied.stderr)
	}
}

func TestReportMissingLedgerCreatesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "none", "ledger.db")
	out := run(t, "report", "--task", "fixture-a", "--ledger", path)
	if out.code != 1 || out.stdout != "" || !strings.Contains(out.stderr, `task "fixture-a" is not in the ledger`) {
		t.Fatalf("%d\n%s%s", out.code, out.stdout, out.stderr)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("report created %s", path)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("report created %s", filepath.Dir(path))
	}
}

func reportTask(id, title string) map[string]any {
	return map[string]any{
		"schema":    "sdf.task/v1",
		"id":        id,
		"title":     title,
		"objective": "Declared before any attempt",
		"base_sha":  strings.Repeat("a", 40),
		"base_tree": strings.Repeat("b", 40),
		"criteria": []any{map[string]any{
			"name": "unit", "argv": []any{"go", "test", "./..."},
			"timeout_s": 600, "expect_exit": 0, "designated": []any{"x_test.go"},
		}},
		"designated_files": []any{map[string]any{
			"path": "x_test.go", "mode": "100644",
			"git_blob": strings.Repeat("c", 40),
			"sha256":   strings.Repeat("d", 64),
		}},
		"secret_scan": true,
	}
}

func canonReport(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}
