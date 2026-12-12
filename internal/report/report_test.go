package report_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/ledger"
	"github.com/paulpham157/sdf/internal/ledger/ledgertest"
	"github.com/paulpham157/sdf/internal/report"
)

func TestGoldenFixturesAtoD(t *testing.T) {
	for _, name := range []string{"A", "B", "C", "D"} {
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
	for _, name := range []string{"A", "B", "C", "D"} {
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
			have := ledgerLeaves(t, s)
			for _, leaf := range leaves {
				if leaf.seq < 1 {
					t.Errorf("%s cites seq %d", leaf.path, leaf.seq)
					continue
				}
				bag, ok := have[leaf.seq]
				if !ok {
					t.Errorf("%s cites seq %d, which is not in the ledger", leaf.path, leaf.seq)
					continue
				}
				key := string(canon(t, leaf.value))
				if bag[key] == 0 {
					t.Errorf("%s value %s is not in ledger seq %d", leaf.path, key, leaf.seq)
					continue
				}
				bag[key]--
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

func TestCostAndAcceptanceAreOmitted(t *testing.T) {
	s := ledgertest.New(t)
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
	verdict := map[string]any{
		"schema": "sdf.verdict/v1", "id": "attempt-cost", "task_id": "fixture-cost",
		"task_hash": hash, "status": "PASS",
		"evidence":   []any{map[string]any{"id": "attempt-cost.01.criterion", "hash": evHash}},
		"cost":       map[string]any{"usd": "1.00", "basis": "computed"},
		"acceptance": map[string]any{"by": "henry"},
		"computed":   "1.00",
	}
	appendRaw(t, s, "sdf.verdict/v1", "attempt-cost", canon(t, verdict))
	rep := mustBuild(t, s, "fixture-cost")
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
	var banned []string
	walkKeys(doc, func(k string) {
		switch k {
		case "cost", "acceptance", "agent_reported", "computed":
			banned = append(banned, k)
		}
	})
	if len(banned) > 0 {
		t.Fatalf("report included %s\n%s", strings.Join(banned, ", "), js.String())
	}
	if len(rep.Messages) != 0 {
		t.Fatalf("messages %#v", rep.Messages)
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
	if s == report.NoAttemptMessage {
		return true
	}
	return strings.HasPrefix(s, "attempt ") && strings.HasSuffix(s, " has no verdict") && len(s) > len("attempt  has no verdict")
}

func number(v any) (int64, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, errors.New("not a number")
	}
	return n.Int64()
}

func ledgerLeaves(t *testing.T, s *ledger.Store) map[int64]map[string]int {
	t.Helper()
	rep, err := s.Verify(context.Background())
	if err != nil || !rep.OK || rep.Head == nil {
		t.Fatalf("verify: %v %+v", err, rep.Failure)
	}
	out := map[int64]map[string]int{}
	for seq := int64(0); seq <= rep.Head.Seq; seq++ {
		payload, entry, err := s.GetBySeq(context.Background(), seq)
		if err != nil {
			t.Fatal(err)
		}
		bag := map[string]int{}
		add := func(v any) { bag[string(canon(t, v))]++ }
		walkPayload(t, payload, add)
		add(json.Number(strconv.FormatInt(entry.Seq, 10)))
		add(string(entry.Kind))
		add(entry.ID)
		add(entry.Hash)
		out[seq] = bag
	}
	return out
}

func walkPayload(t *testing.T, payload []byte, add func(any)) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	var walk func(any)
	walk = func(v any) {
		switch n := v.(type) {
		case map[string]any:
			for _, child := range n {
				walk(child)
			}
		case []any:
			for _, child := range n {
				walk(child)
			}
		default:
			add(v)
		}
	}
	walk(v)
}

func walkKeys(v any, fn func(string)) {
	switch n := v.(type) {
	case map[string]any:
		for k, child := range n {
			fn(k)
			walkKeys(child, fn)
		}
	case []any:
		for _, child := range n {
			walkKeys(child, fn)
		}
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

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
