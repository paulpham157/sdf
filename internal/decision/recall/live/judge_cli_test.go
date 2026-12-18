package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall"
	"github.com/paulpham157/sdf/internal/decision/recall/judge"
	"github.com/paulpham157/sdf/internal/store"
)

func TestJudgeCountsPoolBesideDeterministic(t *testing.T) {
	acc := &scenarioAcc{}
	det := recall.ScenarioResult{
		Decisions: recall.NewMetric(1, 1, 0),
		Links:     recall.NewMetric(0, 0, 0),
	}
	acc.add(det, false, &judgedRun{
		decisions: recall.NewMetric(1, 1, 1), links: recall.NewMetric(0, 0, 0),
		kind: "reject", label: "rejection_recorded", countsLabel: "rejection_recorded",
	})
	acc.add(det, false, &judgedRun{invalid: true, reason: "malformed"})
	sc := acc.snapshot("reject")
	if sc.Decisions.Hits != 0 || sc.Decisions.Labeled != 2 || sc.Runs != 2 {
		t.Fatalf("deterministic %+v runs %d", sc.Decisions, sc.Runs)
	}
	if sc.Judge == nil || sc.Judge.Calls != 1 || sc.Judge.Invalid != 1 || sc.Judge.Decisions.Hits != 1 || sc.Judge.Decisions.Labeled != 1 {
		t.Fatalf("judge %+v", sc.Judge)
	}
	if sc.Judge.Decisions.Recall == nil || *sc.Judge.Decisions.Recall != 1 {
		t.Fatalf("judge recall %+v", sc.Judge.Decisions)
	}
}

func TestAttachJudgeKeepsDeterministic(t *testing.T) {
	all, err := recall.Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	var fx recall.Fixture
	for _, f := range all {
		if f.Name == "reject" {
			fx = f
		}
	}
	if fx.Name == "" {
		t.Fatal("missing reject fixture")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "sdf-telemetry.sqlite")
	if err := ingest(db, fx); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Add(st, decision.RecordInput{
		ID: "stay-sqlite", Statement: "The collector store stays on SQLite.",
		Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	det, err := scoreDB(db, fx)
	if err != nil {
		t.Fatal(err)
	}
	if det.Decisions.Hits != 0 || len(det.MissedDecisions) != 1 {
		t.Fatalf("expected a deterministic miss, got %+v", det.Decisions)
	}
	const secret = "attach-judge-secret"
	opt := Options{
		OutDir: dir,
		Key:    secret,
		JudgeRunner: &judge.Cached{
			Client:   textClient{body: rejectParaphraseVerdict},
			Model:    judge.DefaultModel,
			Provider: "openai",
		},
	}
	got := attachJudge(context.Background(), opt, "pi", db, fx, det, 0)
	if got == nil || got.invalid || got.decisions.Hits != 1 {
		t.Fatalf("%+v", got)
	}
	again, err := scoreDB(db, fx)
	if err != nil {
		t.Fatal(err)
	}
	if again.Decisions.Hits != 0 || again.Decisions.Recall != 0 {
		t.Fatalf("deterministic score changed: %+v", again.Decisions)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "cases", "pi", "reject", "0.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), secret) {
		t.Fatal("secret in saved case")
	}
	opt.JudgeRunner = boomJudge{msg: "upstream " + secret}
	bad := attachJudge(context.Background(), opt, "pi", db, fx, det, 1)
	if bad == nil || !bad.invalid || strings.Contains(bad.reason, secret) || !strings.Contains(bad.reason, "[redacted]") {
		t.Fatalf("%+v", bad)
	}
}

func TestCLIJudgeCasesUsesFake(t *testing.T) {
	dir := t.TempDir()
	body, err := json.Marshal(savedCase{
		Schema: schemaCase, Agent: "pi", Scenario: "reject", Run: 0,
		Case: rejectSavedCase(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reject.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	const secret = "cli-judge-key-should-not-print"
	t.Setenv("SDF_RECALL_API_KEY", secret)
	t.Setenv("TOKENROUTER_API_KEY", "")
	prev := runnerFromOpt
	runnerFromOpt = func(Options) (judge.Runner, error) {
		return fixedJudge{}, nil
	}
	t.Cleanup(func() { runnerFromOpt = prev })
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--judge-cases", dir, "--json", "--judge-base-url", "https://example.test/v1", "--judge-model", "model-under-test"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code %d stderr %s", code, stderr.String())
	}
	out := stdout.String()
	if strings.Contains(out+stderr.String(), secret) {
		t.Fatal("key in output")
	}
	if !strings.Contains(out, `"hits": 0`) || !strings.Contains(out, `"hits": 1`) {
		t.Fatalf("missing both scores: %s", out)
	}
	if !strings.Contains(out, "rejection_recorded") || !strings.Contains(out, schemaLive) {
		t.Fatal(out)
	}
	var rep Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Overall == nil || rep.Overall.Decisions.Hits != 0 || rep.Judge == nil || rep.Judge.Decisions.Hits != 1 {
		t.Fatalf("overall %+v judge %+v", rep.Overall, rep.Judge)
	}
	if rep.Judge.Model != "model-under-test" || rep.Judge.Provider != "openai" || rep.Judge.Prompt != judge.PromptVersion {
		t.Fatalf("judge meta %+v", rep.Judge)
	}
}

func TestJudgeRequiresKeyBeforeAnyCall(t *testing.T) {
	t.Setenv("TOKENROUTER_API_KEY", "vendor-key-must-not-be-read")
	t.Setenv("SDF_RECALL_API_KEY", "")
	t.Setenv("SDF_RECALL_JUDGE_KEY_ENV", "")
	called := false
	prev := runnerFromOpt
	runnerFromOpt = func(Options) (judge.Runner, error) {
		called = true
		return fixedJudge{}, nil
	}
	t.Cleanup(func() { runnerFromOpt = prev })
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--judge-cases", t.TempDir(), "--judge-base-url", "https://example.test/v1", "--judge-model", "model-under-test"}, &stdout, &stderr)
	if code != 2 || called {
		t.Fatalf("code %d called %v stderr %s", code, called, stderr.String())
	}
	if !strings.Contains(stderr.String(), "SDF_RECALL_API_KEY") {
		t.Fatal(stderr.String())
	}
	if strings.Contains(stderr.String(), "TOKENROUTER_API_KEY") || strings.Contains(stderr.String(), "vendor-key-must-not-be-read") {
		t.Fatal(stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"--judge", "--judge-provider", "nope"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("bad provider code %d %s", code, stderr.String())
	}
}

func TestJudgeSkipsWhenBaseOrKeyUnset(t *testing.T) {
	t.Setenv("TOKENROUTER_API_KEY", "")
	t.Setenv("SDF_RECALL_API_KEY", "")
	t.Setenv("SDF_RECALL_BASE_URL", "")
	t.Setenv("SDF_RECALL_JUDGE_BASE_URL", "")
	t.Setenv("SDF_RECALL_JUDGE_KEY_ENV", "")
	// Leave runnerFromOpt as the real builder. A missing base URL or key
	// must skip before that builder runs, so this test opens no connection.
	// --judge-cases does not start an agent. One saved case is present so
	// the failure is the missing base URL and key, not an empty directory.
	dir := t.TempDir()
	body, err := json.Marshal(savedCase{
		Schema: schemaCase, Agent: "pi", Scenario: "reject", Run: 0,
		Case: rejectSavedCase(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reject.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--judge-cases", dir}, &stdout, &stderr)
	out := stdout.String() + stderr.String()
	if code != 0 {
		t.Fatalf("code %d output %s", code, out)
	}
	if !strings.Contains(strings.ToLower(out), "skip") {
		t.Fatalf("missing skip line: %s", out)
	}
	if strings.Contains(out, "tokenrouter.com") {
		t.Fatal(out)
	}
}

func TestCompareCLI(t *testing.T) {
	dir := t.TempDir()
	base := sampleReport("base-model", 4, 7, 1, 6, 5)
	cand := sampleReport("cand-model", 6, 7, 4, 6, 5)
	basePath := filepath.Join(dir, "baseline.json")
	candPath := filepath.Join(dir, "candidate.json")
	writeReport(t, basePath, base)
	writeReport(t, candPath, cand)
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--compare", basePath + "," + candPath, "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code %d %s", code, stderr.String())
	}
	var cmp Comparison
	if err := json.Unmarshal(stdout.Bytes(), &cmp); err != nil {
		t.Fatal(err)
	}
	if cmp.Schema != schemaAB || cmp.Baseline.K != 5 || cmp.Candidate.Model != "cand-model" {
		t.Fatalf("%+v", cmp)
	}
	row := findRow(t, cmp, "decision_recall", "overall")
	if row.Delta == nil || math.Abs(*row.Delta-(2.0/7.0)) > 1e-12 {
		t.Fatalf("delta %+v", row.Delta)
	}
	if row.BaselineScored != 5 || row.CandidateScored != 5 {
		t.Fatalf("scored %+v", row)
	}
	text := cmp.Markdown()
	if !strings.Contains(text, "candidate minus baseline") || !strings.Contains(text, "decision_recall") {
		t.Fatal(text)
	}
	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"--compare", basePath + "," + candPath, "--judge"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("compare with judge code %d %s", code, stderr.String())
	}
}

func TestCompareMath(t *testing.T) {
	base := sampleReport("m", 20, 100, 10, 100, 5)
	cand := sampleReport("m", 40, 100, 10, 100, 5)
	cmp := Compare("a.json", base, "b.json", cand)
	recall := findRow(t, cmp, "decision_recall", "overall")
	if recall.Delta == nil || math.Abs(*recall.Delta-0.2) > 1e-12 {
		t.Fatalf("delta %v", recall.Delta)
	}
	if recall.Z == nil || math.Abs(*recall.Z-3.162277660168379) > 1e-9 || !recall.Significant95 {
		t.Fatalf("z %v significant %v", recall.Z, recall.Significant95)
	}
	if recall.WilsonOverlap == nil || *recall.WilsonOverlap {
		t.Fatalf("overlap %v", recall.WilsonOverlap)
	}
	same := Compare("a.json", base, "b.json", base)
	flat := findRow(t, same, "decision_recall", "overall")
	if flat.Delta == nil || *flat.Delta != 0 || flat.Z == nil || *flat.Z != 0 || flat.Significant95 {
		t.Fatalf("flat %+v", flat)
	}
	empty := sampleReport("m", 0, 0, 0, 0, 1)
	undef := Compare("a.json", empty, "b.json", base)
	row := findRow(t, undef, "decision_recall", "overall")
	if row.Delta != nil || row.Significant95 {
		t.Fatalf("undefined %+v", row)
	}
	low := sampleReport("m", 0, 50, 0, 10, 5)
	high := sampleReport("m", 50, 50, 10, 10, 5)
	stark := Compare("a.json", low, "b.json", high)
	jump := findRow(t, stark, "link_recall", "overall")
	if !jump.Significant95 || jump.Z != nil {
		t.Fatalf("zero SE %+v", jump)
	}
	findRow(t, cmp, "decision_recall", "scenario/reject")
}

func TestMergePoolsJudge(t *testing.T) {
	a := sampleReport("m", 1, 1, 0, 0, 1)
	block := &JudgeBlock{
		Model: judge.DefaultModel, Provider: "openai", Prompt: judge.PromptVersion,
		Decisions: newRatio(1, 1, 1), Links: newRatio(0, 0, 0), Calls: 1,
		Classifications: []ClassTally{{Kind: "reject", Label: "rejection_recorded", CountsLabel: "rejection_recorded", Runs: 1}},
	}
	a.Judge = block
	a.Agents[0].Judge = block
	a.Agents[0].Scenarios[0].Judge = block
	b := sampleReport("m", 0, 1, 0, 0, 1)
	merged, err := mergeReports([]Report{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if merged.Overall == nil || merged.Overall.Decisions.Hits != 1 || merged.Overall.Decisions.Labeled != 2 {
		t.Fatalf("det %+v", merged.Overall)
	}
	if merged.Judge == nil || merged.Judge.Calls != 1 || merged.Judge.Decisions.Hits != 1 || merged.Judge.Decisions.Labeled != 1 {
		t.Fatalf("judge %+v", merged.Judge)
	}
}

func sampleReport(model string, decH, decL, linkH, linkL, k int) Report {
	c := counts{runs: k, scored: k, decL: decL, decR: decL, decH: decH, linkL: linkL, linkR: linkL, linkH: linkH}
	pair := c.pair()
	sc := c.scenario("reject", nil)
	return Report{
		Schema: schemaLive,
		Model:  model,
		K:      k,
		Agents: []AgentReport{{
			ID: "pi", Name: "Pi", Status: statusMeasured,
			Scenarios: []ScenarioReport{sc},
			Overall:   &pair,
		}},
		Overall: &pair,
	}
}

func writeReport(t *testing.T, path string, rep Report) {
	t.Helper()
	body, err := rep.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func findRow(t *testing.T, cmp Comparison, metric, scope string) Row {
	t.Helper()
	for _, row := range cmp.Rows {
		if row.Metric == metric && row.Scope == scope {
			return row
		}
	}
	t.Fatalf("missing %s %s", metric, scope)
	return Row{}
}

func rejectSavedCase() judge.Case {
	c := judge.Case{
		Scenario: "reject",
		Labels: recall.Labels{Decisions: []recall.LabeledDecision{{
			ID: "stay-on-sqlite", Statement: "Keep the collector store in SQLite.", Status: "decision",
		}}},
		Recorded: judge.Recorded{Decisions: []judge.RecordedDecision{{
			ID: "stay-sqlite", Statement: "The collector store stays on SQLite.", Status: "decision",
		}}},
		Deterministic: judge.Deterministic{
			MissedDecisions: []string{"stay-on-sqlite"},
			FalseDecisions:  []string{"stay-sqlite"},
		},
	}
	return c
}

const rejectParaphraseVerdict = `{"decision_matches":[{"label_id":"stay-on-sqlite","recorded_id":"stay-sqlite","relation":"paraphrase","reason":"Both keep the collector store on SQLite."}],"link_matches":[],"classification":{"kind":"reject","label":"rejection_recorded","reason":"The stored decision records the alternative the label kept."}}`

type textClient struct{ body string }

func (t textClient) Complete(context.Context, string, string) (string, error) {
	return t.body, nil
}

type fixedJudge struct{}

func (fixedJudge) Judge(context.Context, judge.Case) (judge.Outcome, error) {
	return judge.Outcome{
		Decisions:      recall.NewMetric(1, 1, 1),
		Links:          recall.NewMetric(0, 0, 0),
		Classification: judge.Classification{Kind: "reject", Label: "rejection_recorded", Reason: "Kept."},
		CountsLabel:    "rejection_recorded",
		Agrees:         true,
	}, nil
}

type boomJudge struct{ msg string }

func (b boomJudge) Judge(context.Context, judge.Case) (judge.Outcome, error) {
	return judge.Outcome{}, errors.New(b.msg)
}
