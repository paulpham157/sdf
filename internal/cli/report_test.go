package cli_test

import (
	"context"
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
