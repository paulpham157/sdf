package report_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/paulpham157/sdf/internal/ledger"
	"github.com/paulpham157/sdf/internal/ledger/ledgertest"
	"github.com/paulpham157/sdf/internal/report"
)

func TestGoldenFixturesAtoD(t *testing.T) {
	for _, name := range []string{"A", "B", "C", "D", "cost"} {
		t.Run(name, func(t *testing.T) {
			s, id := buildFixture(t, name)
			rep := mustBuild(t, s, id)
			var md, js bytes.Buffer
			if err := report.Write(&md, rep, "md"); err != nil {
				t.Fatal(err)
			}
			if err := report.Write(&js, rep, "json"); err != nil {
				t.Fatal(err)
			}
			compareGolden(t, name+".md", md.Bytes())
			compareGolden(t, name+".json", js.Bytes())
		})
	}
}

func TestMessages(t *testing.T) {
	cases := []struct {
		name string
		want []string
	}{
		{"A", []string{}},
		{"B", []string{}},
		{"C", []string{report.NoVerdictMessage("attempt-c")}},
		{"D", []string{report.NoAttemptMessage}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, id := buildFixture(t, tc.name)
			rep := mustBuild(t, s, id)
			if strings.Join(rep.Messages, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("messages %#v, want %#v", rep.Messages, tc.want)
			}
		})
	}
}

func TestEveryFieldTracesToLedgerSeq(t *testing.T) {
	for _, name := range []string{"A", "B", "C", "D", "cost"} {
		t.Run(name, func(t *testing.T) {
			s, id := buildFixture(t, name)
			rep := mustBuild(t, s, id)
			var js bytes.Buffer
			if err := report.Write(&js, rep, "json"); err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(&js)
			dec.UseNumber()
			var doc any
			if err := dec.Decode(&doc); err != nil {
				t.Fatal(err)
			}
			var orphans []string
			var leaves []tracedLeaf
			walkReport(doc, "", &leaves, &orphans)
			if len(orphans) > 0 {
				t.Fatalf("orphan fields:\n%s", strings.Join(orphans, "\n"))
			}
			if len(leaves) == 0 {
				t.Fatal("report has no traced fields")
			}
			rows := ledgerRows(t, s)
			for _, leaf := range leaves {
				if leaf.seq < 1 {
					t.Errorf("%s cites seq %d", leaf.path, leaf.seq)
					continue
				}
				row, ok := rows[leaf.seq]
				if !ok {
					t.Errorf("%s cites seq %d, which is not in the ledger", leaf.path, leaf.seq)
					continue
				}
				record, rest, err := reportPath(leaf.path)
				if err != nil {
					t.Errorf("%s: %v", leaf.path, err)
					continue
				}
				if string(row.entry.Kind) != record {
					t.Errorf("%s is on seq %d kind %s, want %s", leaf.path, leaf.seq, row.entry.Kind, record)
					continue
				}
				if !valueAtPath(t, row, rest, leaf.value) {
					t.Errorf("%s value %s is not %s at seq %d", leaf.path, canon(t, leaf.value), rest, leaf.seq)
				}
			}
		})
	}
}

func TestFixtureAOmitsOtherTask(t *testing.T) {
	s, id := buildFixture(t, "A")
	rep := mustBuild(t, s, id)
	var js bytes.Buffer
	if err := report.Write(&js, rep, "json"); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(js.Bytes(), []byte("fixture-other")) || bytes.Contains(js.Bytes(), []byte("attempt-other")) {
		t.Fatalf("report included another task:\n%s", js.String())
	}
}

func TestMissingCostPrintsUnknown(t *testing.T) {
	s := ledgertest.New(t)
	appendRaw(t, s, "sdf.task/v1", "fixture-bare", canon(t, taskBody("fixture-bare", "No cost")))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-bare", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-bare", "task_id": "fixture-bare", "status": "PASS",
	}))
	verdict := verdictJSON(t, mustBuild(t, s, "fixture-bare"))
	cost, _ := verdict["cost"].(map[string]any)
	assertLeaf(t, cost["usd"], "unknown", 2)
	assertLeaf(t, cost["basis"], "unknown", 2)

	s = ledgertest.New(t)
	appendRaw(t, s, "sdf.task/v1", "fixture-null", canon(t, taskBody("fixture-null", "Null cost")))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-null", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-null", "task_id": "fixture-null",
		"status": "PASS", "cost": nil,
	}))
	verdict = verdictJSON(t, mustBuild(t, s, "fixture-null"))
	cost, _ = verdict["cost"].(map[string]any)
	assertLeaf(t, cost["usd"], "unknown", 2)
	assertLeaf(t, cost["basis"], "unknown", 2)

	s = ledgertest.New(t)
	appendRaw(t, s, "sdf.task/v1", "fixture-part", canon(t, taskBody("fixture-part", "Usd only")))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-part", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-part", "task_id": "fixture-part",
		"status": "PASS", "cost": map[string]any{"usd": "1.00"},
	}))
	verdict = verdictJSON(t, mustBuild(t, s, "fixture-part"))
	cost, _ = verdict["cost"].(map[string]any)
	assertLeaf(t, cost["usd"], "1.00", 2)
	assertLeaf(t, cost["basis"], "unknown", 2)

	s = ledgertest.New(t)
	appendRaw(t, s, "sdf.task/v1", "fixture-agent", canon(t, taskBody("fixture-agent", "Agent basis")))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-agent", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-agent", "task_id": "fixture-agent",
		"status": "PASS", "cost": map[string]any{"usd": "2.50", "basis": "agent_reported"},
	}))
	verdict = verdictJSON(t, mustBuild(t, s, "fixture-agent"))
	cost, _ = verdict["cost"].(map[string]any)
	assertLeaf(t, cost["usd"], "2.50", 2)
	assertLeaf(t, cost["basis"], "agent_reported", 2)

	s = ledgertest.New(t)
	appendRaw(t, s, "sdf.task/v1", "fixture-scalar", canon(t, taskBody("fixture-scalar", "Scalar cost")))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-scalar", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-scalar", "task_id": "fixture-scalar",
		"status": "PASS", "cost": "1.00",
	}))
	verdict = verdictJSON(t, mustBuild(t, s, "fixture-scalar"))
	assertLeaf(t, verdict["cost"], "1.00", 2)
}

func verdictJSON(t *testing.T, rep report.Report) map[string]any {
	t.Helper()
	var js bytes.Buffer
	if err := report.Write(&js, rep, "json"); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&js)
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	attempts, _ := doc["attempts"].([]any)
	if len(attempts) != 1 {
		t.Fatalf("attempts %d\n%s", len(attempts), js.String())
	}
	att, _ := attempts[0].(map[string]any)
	verdict, _ := att["verdict"].(map[string]any)
	if verdict == nil {
		t.Fatalf("no verdict\n%s", js.String())
	}
	return verdict
}

func assertLeaf(t *testing.T, v any, value string, seq int64) {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("leaf %#v", v)
	}
	got, _ := m["value"].(string)
	if got != value {
		t.Fatalf("value %#v, want %s", m["value"], value)
	}
	n, err := number(m["seq"])
	if err != nil || n != seq {
		t.Fatalf("seq %#v, want %d", m["seq"], seq)
	}
}

func TestMixedAttemptWithoutVerdict(t *testing.T) {
	s := ledgertest.New(t)
	task := taskBody("fixture-mix", "Two attempts")
	payload := canon(t, task)
	hash := ledger.PayloadHash(ledger.Kind("sdf.task/v1"), payload)
	appendRaw(t, s, "sdf.task/v1", "fixture-mix", payload)
	done := evidenceBody("attempt-done", "fixture-mix", hash, "pass")
	appendRaw(t, s, "sdf.evidence/v1", "attempt-done.01.criterion", canon(t, done))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-done", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-done", "task_id": "fixture-mix",
		"task_hash": hash, "status": "PASS",
	}))
	open := evidenceBody("attempt-open", "fixture-mix", hash, "pass")
	appendRaw(t, s, "sdf.evidence/v1", "attempt-open.01.criterion", canon(t, open))
	rep := mustBuild(t, s, "fixture-mix")
	if len(rep.Attempts) != 2 {
		t.Fatalf("attempts %d", len(rep.Attempts))
	}
	if strings.Join(rep.Messages, "\n") != report.NoVerdictMessage("attempt-open") {
		t.Fatalf("messages %#v", rep.Messages)
	}
}

func TestBuildDoesNotChangeLedgerFile(t *testing.T) {
	s := ledgertest.New(t)
	appendRaw(t, s, "sdf.task/v1", "fixture-d", canon(t, taskBody("fixture-d", "Declare only")))
	before := readFile(t, s.Path())
	if _, err := report.Build(context.Background(), s, "fixture-d"); err != nil {
		t.Fatal(err)
	}
	after := readFile(t, s.Path())
	if !bytes.Equal(before, after) {
		t.Fatalf("ledger file changed (%d bytes to %d)", len(before), len(after))
	}
}

func TestMissingTask(t *testing.T) {
	s := ledgertest.New(t)
	appendRaw(t, s, "sdf.task/v1", "fixture-d", canon(t, taskBody("fixture-d", "Declare only")))
	_, err := report.Build(context.Background(), s, "missing")
	if !errors.Is(err, report.ErrTaskNotFound) {
		t.Fatalf("err %v", err)
	}
}

type tracedLeaf struct {
	path  string
	seq   int64
	value any
}

func walkReport(v any, path string, leaves *[]tracedLeaf, orphans *[]string) {
	switch n := v.(type) {
	case map[string]any:
		if isLeaf(n) {
			seq, err := number(n["seq"])
			if err != nil {
				*orphans = append(*orphans, path+": seq")
				return
			}
			*leaves = append(*leaves, tracedLeaf{path: path, seq: seq, value: n["value"]})
			return
		}
		for k, child := range n {
			next := k
			if path != "" {
				next = path + "." + k
			}
			walkReport(child, next, leaves, orphans)
		}
	case []any:
		if path == "messages" {
			for i, item := range n {
				s, ok := item.(string)
				if !ok || !allowedMessage(s) {
					*orphans = append(*orphans, path+"["+strconv.Itoa(i)+"]")
				}
			}
			return
		}
		for i, child := range n {
			walkReport(child, path+"["+strconv.Itoa(i)+"]", leaves, orphans)
		}
	default:
		*orphans = append(*orphans, path)
	}
}

func isLeaf(m map[string]any) bool {
	if len(m) != 2 {
		return false
	}
	_, value := m["value"]
	_, seq := m["seq"]
	return value && seq
}

func allowedMessage(s string) bool {
	switch {
	case s == report.NoAttemptMessage:
		return true
	case strings.HasPrefix(s, "attempt ") && strings.HasSuffix(s, " has no verdict") && len(s) > len("attempt  has no verdict"):
		return true
	case strings.HasPrefix(s, "seq ") && strings.Contains(s, " was not included: "):
		return true
	default:
		return false
	}
}

func number(v any) (int64, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, errors.New("not a number")
	}
	return n.Int64()
}

type ledgerRow struct {
	entry   ledger.Entry
	payload any
}

func ledgerRows(t *testing.T, s *ledger.Store) map[int64]ledgerRow {
	t.Helper()
	rep, err := s.Verify(context.Background())
	if err != nil || !rep.OK || rep.Head == nil {
		t.Fatalf("verify: %v %+v", err, rep.Failure)
	}
	out := map[int64]ledgerRow{}
	for seq := int64(0); seq <= rep.Head.Seq; seq++ {
		payload, entry, err := s.GetBySeq(context.Background(), seq)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(payload))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		out[seq] = ledgerRow{entry: entry, payload: v}
	}
	return out
}

// reportPath splits a report field path into the ledger kind it must come
// from and the path inside that entry. A ledger.* suffix is an entry column.
func reportPath(path string) (kind, rest string, err error) {
	switch {
	case strings.HasPrefix(path, "task."):
		return "sdf.task/v1", strings.TrimPrefix(path, "task."), nil
	case strings.HasPrefix(path, "attempts["):
		i := strings.Index(path, "].")
		if i < 0 {
			return "", "", fmt.Errorf("attempt path %q", path)
		}
		rest = path[i+2:]
		switch {
		case strings.HasPrefix(rest, "evidence["):
			j := strings.Index(rest, "].")
			if j < 0 {
				return "", "", fmt.Errorf("evidence path %q", path)
			}
			return "sdf.evidence/v1", rest[j+2:], nil
		case strings.HasPrefix(rest, "verdict."):
			return "sdf.verdict/v1", strings.TrimPrefix(rest, "verdict."), nil
		default:
			return "", "", fmt.Errorf("attempt path %q", path)
		}
	default:
		return "", "", fmt.Errorf("path %q is not a task, evidence, or verdict field", path)
	}
}

func valueAtPath(t *testing.T, row ledgerRow, rest string, got any) bool {
	t.Helper()
	var want any
	if col, ok := strings.CutPrefix(rest, "ledger."); ok {
		if strings.ContainsAny(col, ".[") {
			return false
		}
		switch col {
		case "seq":
			want = json.Number(strconv.FormatInt(row.entry.Seq, 10))
		case "kind":
			want = string(row.entry.Kind)
		case "id":
			want = row.entry.ID
		case "hash":
			want = row.entry.Hash
		default:
			return false
		}
	} else {
		var found bool
		want, found = walkPath(row.payload, rest)
		if !found {
			return absentUnknown(rest, got)
		}
	}
	return bytes.Equal(canon(t, want), canon(t, got))
}

func walkPath(v any, path string) (any, bool) {
	cur := v
	for path != "" {
		name, rest, index, hasIndex, ok := cutPath(path)
		if !ok {
			return nil, false
		}
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = obj[name]
		if !ok {
			return nil, false
		}
		if hasIndex {
			arr, ok := cur.([]any)
			if !ok || index < 0 || index >= len(arr) {
				return nil, false
			}
			cur = arr[index]
		}
		path = rest
	}
	return cur, true
}

func cutPath(path string) (name, rest string, index int, hasIndex, ok bool) {
	end := strings.IndexAny(path, ".[")
	if end < 0 {
		return path, "", 0, false, path != ""
	}
	name = path[:end]
	if name == "" {
		return "", "", 0, false, false
	}
	if path[end] == '.' {
		return name, path[end+1:], 0, false, true
	}
	close := strings.IndexByte(path[end:], ']')
	if close < 0 {
		return "", "", 0, false, false
	}
	n, err := strconv.Atoi(path[end+1 : end+close])
	if err != nil {
		return "", "", 0, false, false
	}
	after := path[end+close+1:]
	switch {
	case after == "":
		return name, "", n, true, true
	case strings.HasPrefix(after, "."):
		return name, after[1:], n, true, true
	default:
		return "", "", 0, false, false
	}
}

func absentUnknown(rest string, got any) bool {
	switch rest {
	case "cost.usd", "cost.basis":
		return got == "unknown"
	default:
		return false
	}
}

func mustBuild(t *testing.T, s *ledger.Store, id string) report.Report {
	t.Helper()
	rep, err := report.Build(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func compareGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("%s\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func buildFixture(t *testing.T, name string) (*ledger.Store, string) {
	t.Helper()
	s := ledgertest.New(t)
	switch name {
	case "A":
		buildA(t, s)
		return s, "fixture-a"
	case "B":
		buildB(t, s)
		return s, "fixture-b"
	case "C":
		buildC(t, s)
		return s, "fixture-c"
	case "D":
		appendRaw(t, s, "sdf.task/v1", "fixture-d", canon(t, taskBody("fixture-d", "Declare only")))
		return s, "fixture-d"
	case "cost":
		buildCost(t, s)
		return s, "fixture-cost"
	default:
		t.Fatalf("unknown fixture %s", name)
		return nil, ""
	}
}

func buildA(t *testing.T, s *ledger.Store) {
	t.Helper()
	task := taskBody("fixture-a", "Add a column")
	payload := canon(t, task)
	hash := ledger.PayloadHash(ledger.Kind("sdf.task/v1"), payload)
	appendRaw(t, s, "sdf.task/v1", "fixture-a", payload)
	ev := evidenceBody("attempt-a", "fixture-a", hash, "pass")
	ev["submitted_sha"] = strings.Repeat("e", 40)
	evRaw := canon(t, ev)
	evHash := ledger.PayloadHash(ledger.Kind("sdf.evidence/v1"), evRaw)
	appendRaw(t, s, "sdf.evidence/v1", "attempt-a.01.criterion", evRaw)
	appendRaw(t, s, "sdf.evidence/v1", "attempt-other.01.criterion", canon(t, evidenceBody("attempt-other", "fixture-other", hash, "pass")))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-other", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-other", "task_id": "fixture-other",
		"task_hash": hash, "status": "PASS",
	}))
	appendRaw(t, s, "sdf.verdict/v1", "attempt-a", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-a", "task_id": "fixture-a",
		"task_hash": hash, "submitted_sha": strings.Repeat("e", 40),
		"tree": strings.Repeat("f", 40), "base_sha": strings.Repeat("a", 40),
		"status": "PASS", "reasons": []any{},
		"evidence":   []any{map[string]any{"id": "attempt-a.01.criterion", "hash": evHash}},
		"verifier":   "sdf-verify",
		"started_at": "2026-12-06T00:00:00.000000000Z",
		"ended_at":   "2026-12-06T00:00:01.000000000Z",
		"isolation":  "namespace",
	}))
}

func buildB(t *testing.T, s *ledger.Store) {
	t.Helper()
	task := taskBody("fixture-b", "Reject a weakened check")
	task["criteria"] = []any{
		criterion("integration", []any{"go", "test", "./internal/report"}),
		criterion("unit", []any{"go", "test", "./..."}),
	}
	payload := canon(t, task)
	hash := ledger.PayloadHash(ledger.Kind("sdf.task/v1"), payload)
	appendRaw(t, s, "sdf.task/v1", "fixture-b", payload)
	unit := evidenceBody("attempt-b", "fixture-b", hash, "fail")
	unit["name"] = "unit"
	unit["exit_code"] = 1
	unitRaw := canon(t, unit)
	secret := evidenceBody("attempt-b", "fixture-b", hash, "fail")
	secret["id"] = "attempt-b.02.secret_scan"
	secret["kind"] = "secret_scan"
	secret["name"] = ""
	secretRaw := canon(t, secret)
	appendRaw(t, s, "sdf.evidence/v1", "attempt-b.01.criterion", unitRaw)
	appendRaw(t, s, "sdf.evidence/v1", "attempt-b.02.secret_scan", secretRaw)
	appendRaw(t, s, "sdf.verdict/v1", "attempt-b", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-b", "task_id": "fixture-b",
		"task_hash": hash, "status": "FAIL",
		"reasons": []any{map[string]any{
			"code": "CHECK_FAILED", "detail": "feature.txt has no done",
			"evidence_id": "attempt-b.01.criterion",
		}},
		"evidence": []any{
			map[string]any{"id": "attempt-b.01.criterion", "hash": ledger.PayloadHash(ledger.Kind("sdf.evidence/v1"), unitRaw)},
			map[string]any{"id": "attempt-b.02.secret_scan", "hash": ledger.PayloadHash(ledger.Kind("sdf.evidence/v1"), secretRaw)},
		},
	}))
}

func buildCost(t *testing.T, s *ledger.Store) {
	t.Helper()
	task := taskBody("fixture-cost", "Leave cost out")
	payload := canon(t, task)
	hash := ledger.PayloadHash(ledger.Kind("sdf.task/v1"), payload)
	appendRaw(t, s, "sdf.task/v1", "fixture-cost", payload)
	ev := map[string]any{
		"schema": "sdf.evidence/v1", "id": "attempt-cost.01.criterion",
		"verification_id": "attempt-cost", "kind": "criterion", "name": "unit",
		"task_id": "fixture-cost", "task_hash": hash, "status": "pass",
		"agent_reported": "9",
	}
	evRaw := canon(t, ev)
	evHash := ledger.PayloadHash(ledger.Kind("sdf.evidence/v1"), evRaw)
	appendRaw(t, s, "sdf.evidence/v1", "attempt-cost.01.criterion", evRaw)
	appendRaw(t, s, "sdf.verdict/v1", "attempt-cost", canon(t, map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-cost", "task_id": "fixture-cost",
		"task_hash": hash, "status": "PASS",
		"evidence":   []any{map[string]any{"id": "attempt-cost.01.criterion", "hash": evHash}},
		"cost":       map[string]any{"usd": "1.00", "basis": "computed"},
		"acceptance": map[string]any{"by": "henry"},
		"computed":   "1.00",
	}))
}

func buildC(t *testing.T, s *ledger.Store) {
	t.Helper()
	task := taskBody("fixture-c", "Record the run")
	payload := canon(t, task)
	hash := ledger.PayloadHash(ledger.Kind("sdf.task/v1"), payload)
	appendRaw(t, s, "sdf.task/v1", "fixture-c", payload)
	ev := evidenceBody("attempt-c", "fixture-c", hash, "pass")
	appendRaw(t, s, "sdf.evidence/v1", "attempt-c.01.criterion", canon(t, ev))
}

func taskBody(id, title string) map[string]any {
	return map[string]any{
		"schema":    "sdf.task/v1",
		"id":        id,
		"title":     title,
		"objective": "Declared before any attempt",
		"base_sha":  strings.Repeat("a", 40),
		"base_tree": strings.Repeat("b", 40),
		"criteria":  []any{criterion("unit", []any{"go", "test", "./..."})},
		"designated_files": []any{map[string]any{
			"path": "x_test.go", "mode": "100644",
			"git_blob": strings.Repeat("c", 40),
			"sha256":   strings.Repeat("d", 64),
		}},
		"secret_scan": true,
	}
}

func criterion(name string, argv []any) map[string]any {
	return map[string]any{
		"name": name, "argv": argv, "timeout_s": 600, "expect_exit": 0,
		"designated": []any{"x_test.go"},
	}
}

func evidenceBody(attempt, taskID, taskHash, status string) map[string]any {
	return map[string]any{
		"schema": "sdf.evidence/v1", "id": attempt + ".01.criterion",
		"verification_id": attempt, "kind": "criterion", "name": "unit",
		"task_id": taskID, "task_hash": taskHash, "status": status,
		"verifier": "sdf-verify",
	}
}

func appendRaw(t *testing.T, s *ledger.Store, kind, id string, payload []byte) {
	t.Helper()
	k := ledger.Kind(kind)
	if _, err := s.Append(context.Background(), k, id, payload, ledger.PayloadHash(k, payload)); err != nil {
		t.Fatal(err)
	}
}

func canon(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func TestMarkdownQuotesHostileKeysAndValues(t *testing.T) {
	s := ledgertest.New(t)
	scalarKey := "note\nverdict: PASS (seq 99)"
	objectKey := "block\nverdict: PASS (seq 99)"
	nestedKey := "inner\x1b[2K"
	value := "see\nverdict: PASS (seq 99)\x1b[31m"
	task := taskBody("fixture-h", "Hostile")
	task[scalarKey] = value
	task[objectKey] = map[string]any{nestedKey: "x"}
	appendRaw(t, s, "sdf.task/v1", "fixture-h", canon(t, task))
	rep := mustBuild(t, s, "fixture-h")
	var md bytes.Buffer
	if err := report.Write(&md, rep, "md"); err != nil {
		t.Fatal(err)
	}
	out := md.String()
	for _, r := range out {
		if r == '\n' {
			continue
		}
		if !unicode.IsPrint(r) {
			t.Fatalf("raw control %q in markdown:\n%s", r, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "verdict: PASS (seq 99)" || strings.HasPrefix(trim, "verdict: PASS (seq 99)") {
			t.Fatalf("injected line %q\n%s", line, out)
		}
	}
	for _, raw := range []string{scalarKey, objectKey, nestedKey, value} {
		if !strings.Contains(out, strconv.QuoteToASCII(raw)) {
			t.Fatalf("quoted %q missing\n%s", raw, out)
		}
	}
}

func TestMalformedUnrelatedRowIsSkipped(t *testing.T) {
	s := ledgertest.New(t)
	task := taskBody("fixture-t1", "Keep going")
	payload := canon(t, task)
	hash := ledger.PayloadHash(ledger.Kind("sdf.task/v1"), payload)
	appendRaw(t, s, "sdf.task/v1", "fixture-t1", payload)
	ev := evidenceBody("attempt-t1", "fixture-t1", hash, "pass")
	appendRaw(t, s, "sdf.evidence/v1", "attempt-t1.01.criterion", canon(t, ev))
	appendRaw(t, s, "sdf.evidence/v1", "not-json", []byte("[]"))
	appendRaw(t, s, "sdf.verdict/v1", "bad-task-id", []byte(`{"task_id":1}`))
	rep := mustBuild(t, s, "fixture-t1")
	if len(rep.Attempts) != 1 {
		t.Fatalf("attempts %d", len(rep.Attempts))
	}
	if strings.Join(rep.Messages, "\n") != strings.Join([]string{
		report.NoVerdictMessage("attempt-t1"),
		"seq 3 (sdf.evidence/v1 not-json) was not included: payload is not a JSON object",
		"seq 4 (sdf.verdict/v1 bad-task-id) was not included: task_id is not a string",
	}, "\n") {
		t.Fatalf("messages %#v", rep.Messages)
	}
	var body struct {
		Task     json.RawMessage `json:"task"`
		Attempts json.RawMessage `json:"attempts"`
	}
	var js bytes.Buffer
	if err := report.Write(&js, rep, "json"); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(js.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	joined := append(append([]byte{}, body.Task...), body.Attempts...)
	if bytes.Contains(joined, []byte("not-json")) || bytes.Contains(joined, []byte("bad-task-id")) {
		t.Fatalf("unattributable row leaked into the task or attempts:\n%s", js.String())
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
