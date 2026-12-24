package cli_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/check"
	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/store"
)

// Ticket 567 interface locked by these tests:
//
//	sdf label --session ID [--variant TEXT] [--harness TEXT] [--parent-run ID]
//	          [--phase TEXT] [--trial N] [--task ID] [--stop-reason TEXT]
//	          [--gate TEXT] [--db PATH]
//	sdf compare [--db PATH] [--json] [--prices bundled|PATH] [--repo PATH] [--github]
//	sdf reverts --repo PATH [--db PATH] [--json]
//
// Each text label is at most 64 characters. compare --json uses schema
// sdf.compare/v1. A task group’s wilson95 is Wilson95(k, n) where n is the
// labelled sessions in that (task, variant) and k is how many of those
// sessions have gate=pass. merge_outcome is unknown until --github.

const labelCap = 64

type compareDoc struct {
	Schema     string           `json:"schema"`
	Variants   []compareVariant `json:"variants"`
	Tasks      []compareTask    `json:"tasks"`
	ParentRuns []compareParent  `json:"parent_runs"`
}

type compareVariant struct {
	Variant      string         `json:"variant"`
	Sessions     int            `json:"sessions"`
	CostUSD      string         `json:"cost_usd"`
	MergeOutcome string         `json:"merge_outcome"`
	Wilson95     *compareWilson `json:"wilson95"`
}

type compareTask struct {
	Task     string         `json:"task"`
	Variant  string         `json:"variant"`
	Count    int            `json:"count"`
	Wilson95 *compareWilson `json:"wilson95"`
}

type compareParent struct {
	ParentRun string `json:"parent_run"`
	Sessions  int    `json:"sessions"`
	CostUSD   string `json:"cost_usd"`
}

type compareWilson struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

type revertsDoc struct {
	Schema  string `json:"schema"`
	Commits []struct {
		SHA          string `json:"sha"`
		SessionID    string `json:"session_id"`
		Reverted     bool   `json:"reverted"`
		Within30Days bool   `json:"within_30_days"`
	} `json:"commits"`
}

func TestLabelRejectsOverCapUnknownAndMissingSession(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	seedPricedSessionID(t, dbPath, "sess-label")

	over := strings.Repeat("v", labelCap+1)
	got := run(t, "label", "--db", dbPath, "--session", "sess-label", "--variant", over)
	if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "64") || !strings.Contains(got.stderr, "variant") {
		t.Fatalf("over-cap: %d stdout %q stderr %q", got.code, got.stdout, got.stderr)
	}

	unknown := run(t, "label", "--db", dbPath, "--session", "sess-label", "--prompt", "do not store this prompt")
	if unknown.code != 2 || unknown.stdout != "" || !strings.Contains(unknown.stderr, "unrecognized arguments") {
		t.Fatalf("unknown label: %d stdout %q stderr %q", unknown.code, unknown.stdout, unknown.stderr)
	}

	missing := run(t, "label", "--db", dbPath, "--session", "no-such-session", "--variant", "baseline")
	if missing.code != 1 || missing.stdout != "" || !strings.Contains(missing.stderr, "unknown reference") || !strings.Contains(missing.stderr, "no-such-session") {
		t.Fatalf("missing session: %d stdout %q stderr %q", missing.code, missing.stdout, missing.stderr)
	}

	ok64 := strings.Repeat("a", labelCap)
	accepted := run(t, "label", "--db", dbPath, "--session", "sess-label", "--variant", ok64, "--harness", "fp1", "--phase", "test", "--trial", "1", "--task", "ticket-567", "--stop-reason", "done", "--gate", "pass", "--parent-run", "run-1")
	if accepted.code != 0 || accepted.stdout != "" || accepted.stderr != "" {
		t.Fatalf("64-char variant: %d stdout %q stderr %q", accepted.code, accepted.stdout, accepted.stderr)
	}
}

func TestLabelDoesNotStorePromptOrToolText(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	seedPricedSessionID(t, dbPath, "sess-label")
	before := storeDump(t, dbPath)

	prompt := "SECRET-PROMPT-TEXT-ticket-567"
	tool := "SECRET-TOOL-TEXT-ticket-567"
	rejected := run(t, "label", "--db", dbPath, "--session", "sess-label", "--prompt", prompt, "--tool", tool)
	if rejected.code != 2 || !strings.Contains(rejected.stderr, "unrecognized arguments") {
		t.Fatalf("prompt/tool flags: %d %q", rejected.code, rejected.stderr)
	}

	labelled := run(t, "label", "--db", dbPath, "--session", "sess-label", "--variant", "baseline", "--harness", "abc123", "--task", "ticket-567", "--trial", "1")
	if labelled.code != 0 || labelled.stdout != "" || labelled.stderr != "" {
		t.Fatalf("label: %d stdout %q stderr %q", labelled.code, labelled.stdout, labelled.stderr)
	}
	after := storeDump(t, dbPath)
	if strings.Contains(after, prompt) || strings.Contains(after, tool) {
		t.Fatal("label stored prompt or tool text")
	}
	if !strings.Contains(after, "baseline") || !strings.Contains(after, "abc123") {
		t.Fatalf("label set was not stored:\n%s", after)
	}
	if strings.Contains(before, "baseline") {
		t.Fatal("seed already contained the variant")
	}
}

func TestCompareListsTwoVariantsWithCostAndMergeOutcome(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	seedPricedSessionID(t, dbPath, "sess-base")
	seedPricedSessionID(t, dbPath, "sess-skill")
	mustLabel(t, dbPath, "sess-base", "--variant", "baseline", "--harness", "h-base", "--task", "ticket-567", "--trial", "1", "--gate", "fail")
	mustLabel(t, dbPath, "sess-skill", "--variant", "with-skill", "--harness", "h-skill", "--task", "ticket-567", "--trial", "1", "--gate", "pass")

	text := run(t, "compare", "--db", dbPath, "--prices", "bundled")
	if text.code != 0 || text.stderr != "" {
		t.Fatalf("compare text: %d stdout %q stderr %q", text.code, text.stdout, text.stderr)
	}
	for _, want := range []string{"baseline", "with-skill", pricedSessionUSD, "unknown"} {
		if !strings.Contains(text.stdout, want) {
			t.Fatalf("compare text missing %q:\n%s", want, text.stdout)
		}
	}

	out := run(t, "compare", "--db", dbPath, "--prices", "bundled", "--json")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("compare json: %d stdout %q stderr %q", out.code, out.stdout, out.stderr)
	}
	doc := decodeCompare(t, out.stdout)
	if doc.Schema != "sdf.compare/v1" {
		t.Fatalf("schema %q", doc.Schema)
	}
	byVariant := map[string]compareVariant{}
	for _, row := range doc.Variants {
		byVariant[row.Variant] = row
	}
	base, skill := byVariant["baseline"], byVariant["with-skill"]
	if base.Sessions != 1 || skill.Sessions != 1 {
		t.Fatalf("sessions baseline=%d with-skill=%d variants=%+v", base.Sessions, skill.Sessions, doc.Variants)
	}
	if base.CostUSD != pricedSessionUSD || skill.CostUSD != pricedSessionUSD {
		t.Fatalf("cost baseline=%q with-skill=%q", base.CostUSD, skill.CostUSD)
	}
	if base.MergeOutcome != "unknown" || skill.MergeOutcome != "unknown" {
		t.Fatalf("merge baseline=%q with-skill=%q", base.MergeOutcome, skill.MergeOutcome)
	}
}

func TestCompareGroupsTaskRepeatsWithCountAndInterval(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	seedPricedSessionID(t, dbPath, "sess-t1")
	seedPricedSessionID(t, dbPath, "sess-t2")
	mustLabel(t, dbPath, "sess-t1", "--variant", "with-skill", "--task", "ticket-567", "--trial", "1", "--gate", "pass")
	mustLabel(t, dbPath, "sess-t2", "--variant", "with-skill", "--task", "ticket-567", "--trial", "2", "--gate", "fail")

	out := run(t, "compare", "--db", dbPath, "--prices", "bundled", "--json")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d stdout %q stderr %q", out.code, out.stdout, out.stderr)
	}
	doc := decodeCompare(t, out.stdout)
	var group compareTask
	for _, row := range doc.Tasks {
		if row.Task == "ticket-567" && row.Variant == "with-skill" {
			group = row
		}
	}
	if group.Count != 2 {
		t.Fatalf("repeat count %d tasks=%+v", group.Count, doc.Tasks)
	}
	want, ok := decision.Wilson95(1, 2)
	if !ok {
		t.Fatal("Wilson95(1,2)")
	}
	if group.Wilson95 == nil || group.Wilson95.Low != want.Low || group.Wilson95.High != want.High {
		t.Fatalf("wilson %+v want %+v", group.Wilson95, want)
	}

	text := run(t, "compare", "--db", dbPath, "--prices", "bundled")
	if text.code != 0 || !strings.Contains(text.stdout, "ticket-567") || !strings.Contains(text.stdout, "2") {
		t.Fatalf("text repeats: %d %q %q", text.code, text.stdout, text.stderr)
	}
}

func TestCompareSumsParentRunCost(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	seedPricedSessionID(t, dbPath, "sess-test")
	seedPricedSessionID(t, dbPath, "sess-impl")
	seedPricedSessionID(t, dbPath, "sess-other")
	mustLabel(t, dbPath, "sess-test", "--variant", "baseline", "--parent-run", "run-567", "--phase", "test", "--task", "ticket-567", "--trial", "1", "--gate", "pass")
	mustLabel(t, dbPath, "sess-impl", "--variant", "baseline", "--parent-run", "run-567", "--phase", "implement", "--task", "ticket-567", "--trial", "1", "--gate", "pass")
	mustLabel(t, dbPath, "sess-other", "--variant", "baseline", "--parent-run", "run-other", "--phase", "test", "--task", "other", "--trial", "1", "--gate", "pass")

	out := run(t, "compare", "--db", dbPath, "--prices", "bundled", "--json")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d stdout %q stderr %q", out.code, out.stdout, out.stderr)
	}
	doc := decodeCompare(t, out.stdout)
	var parent compareParent
	for _, row := range doc.ParentRuns {
		if row.ParentRun == "run-567" {
			parent = row
		}
	}
	if parent.Sessions != 2 || parent.CostUSD != "0.023976" {
		t.Fatalf("parent run %+v all=%+v", parent, doc.ParentRuns)
	}
}

func TestRevertsFlagsALinkedCommitRevertedWithin30Days(t *testing.T) {
	isolateAgentGit(t)
	dir := hookRepo(t)
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	seedPricedSessionID(t, dbPath, "sess-revert")
	seedPricedSessionID(t, dbPath, "sess-kept")
	reverted := commitSession(t, dir, "sess-revert", "agent change")
	kept := commitSession(t, dir, "sess-kept", "kept change")
	gitRevert(t, dir, reverted)
	mustLabel(t, dbPath, "sess-revert", "--variant", "baseline", "--task", "ticket-567", "--trial", "1")
	mustLabel(t, dbPath, "sess-kept", "--variant", "baseline", "--task", "ticket-567", "--trial", "2")

	before := run(t, "compare", "--db", dbPath, "--prices", "bundled", "--repo", dir, "--json")
	if before.code != 0 {
		t.Fatalf("compare must not scan reverts on read: %d %q", before.code, before.stderr)
	}

	out := run(t, "reverts", "--db", dbPath, "--repo", dir, "--json")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("reverts: %d stdout %q stderr %q", out.code, out.stdout, out.stderr)
	}
	var doc revertsDoc
	if err := json.Unmarshal([]byte(out.stdout), &doc); err != nil {
		t.Fatalf("%v %s", err, out.stdout)
	}
	if doc.Schema != "sdf.reverts/v1" {
		t.Fatalf("schema %q", doc.Schema)
	}
	got := map[string]struct {
		session        string
		reverted, days bool
	}{}
	for _, row := range doc.Commits {
		got[row.SHA] = struct {
			session        string
			reverted, days bool
		}{row.SessionID, row.Reverted, row.Within30Days}
	}
	if row := got[reverted]; row.session != "sess-revert" || !row.reverted || !row.days {
		t.Fatalf("reverted commit %+v in %+v", row, doc.Commits)
	}
	if row := got[kept]; row.session != "sess-kept" || row.reverted || row.days {
		t.Fatalf("kept commit %+v in %+v", row, doc.Commits)
	}
}

func mustLabel(t *testing.T, dbPath, session string, flags ...string) {
	t.Helper()
	args := append([]string{"label", "--db", dbPath, "--session", session}, flags...)
	out := run(t, args...)
	if out.code != 0 || out.stdout != "" || out.stderr != "" {
		t.Fatalf("label %s: %d stdout %q stderr %q", session, out.code, out.stdout, out.stderr)
	}
}

func decodeCompare(t *testing.T, body string) compareDoc {
	t.Helper()
	var doc compareDoc
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("%v %s", err, body)
	}
	return doc
}

func seedPricedSessionID(t *testing.T, dbPath, sessionID string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(check.DefaultDir(), "priced-session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		OTLP struct {
			Signal string          `json:"signal"`
			Body   json.RawMessage `json:"body"`
		} `json:"otlp"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	raw := bytes.ReplaceAll(doc.OTLP.Body, []byte("priced-session"), []byte(sessionID))
	records, err := otlp.Decode(doc.OTLP.Signal, raw, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Insert(records); err != nil {
		t.Fatal(err)
	}
}

func storeDump(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tables, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer tables.Close()
	var b strings.Builder
	for tables.Next() {
		var name string
		if err := tables.Scan(&name); err != nil {
			t.Fatal(err)
		}
		rows, err := db.Query(`SELECT * FROM ` + name)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			rows.Close()
			t.Fatal(err)
		}
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			for _, v := range vals {
				switch x := v.(type) {
				case nil:
				case []byte:
					b.Write(x)
				default:
					b.WriteString(strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(toString(x), "\n", " "), "\t", " ")))
				}
				b.WriteByte(' ')
			}
		}
		rows.Close()
	}
	return b.String()
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		enc, _ := json.Marshal(x)
		return string(enc)
	}
}

func commitSession(t *testing.T, dir, session, subject string) string {
	t.Helper()
	path := filepath.Join(dir, session+".txt")
	if err := os.WriteFile(path, []byte(subject+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", dir, "add", session+".txt")
	cmd.Env = agentGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	return hookCommit(t, dir, subject+"\n\nSDF-Session: "+session+"\n", false)
}

func gitRevert(t *testing.T, dir, sha string) {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "revert", "--no-edit", sha)
	cmd.Env = agentGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git revert: %v %s", err, out)
	}
}
