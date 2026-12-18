package live

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall"
	"github.com/paulpham157/sdf/internal/decision/recall/corpus"
	"github.com/paulpham157/sdf/internal/decision/recall/judge"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

func TestHarnessCompareSkillOnlyWithAutoLink(t *testing.T) {
	base, err := recall.Measure(recall.SkillOnly{})
	if err != nil {
		t.Fatal(err)
	}
	cand, err := recall.Measure(recall.AutoLink{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	basePath := filepath.Join(dir, "skill-only.json")
	candPath := filepath.Join(dir, "autolink.json")
	writeHarness(t, basePath, base)
	writeHarness(t, candPath, cand)
	cmp, err := CompareFiles(basePath, candPath)
	if err != nil {
		t.Fatal(err)
	}
	if cmp.Baseline.Model != "skill-only" || cmp.Candidate.Model != "skill-only+autolink" || cmp.Baseline.K != 1 {
		t.Fatalf("sides %+v %+v", cmp.Baseline, cmp.Candidate)
	}
	for _, metric := range []string{"decision_recall", "link_recall"} {
		row := findRow(t, cmp, metric, "overall")
		if row.Delta == nil || *row.Delta != 0 || row.Significant95 || row.Z == nil || *row.Z != 0 {
			t.Fatalf("%s %+v", metric, row)
		}
		if row.WilsonOverlap == nil || !*row.WilsonOverlap {
			t.Fatalf("%s overlap %+v", metric, row.WilsonOverlap)
		}
		if row.BaselineHits != 0 || row.CandidateHits != 0 {
			t.Fatalf("%s hits %+v", metric, row)
		}
	}
	if findRow(t, cmp, "decision_recall", "overall").BaselineN != 7 || findRow(t, cmp, "link_recall", "overall").BaselineN != 6 {
		t.Fatal("denominators")
	}
	for _, metric := range []string{"decision_precision", "link_precision"} {
		row := findRow(t, cmp, metric, "overall")
		if row.Delta != nil || row.Significant95 || row.Baseline != nil || row.Candidate != nil {
			t.Fatalf("%s should be undefined: %+v", metric, row)
		}
	}
	var stdout, stderr strings.Builder
	code := RunCLI(context.Background(), []string{"--compare", basePath + "," + candPath, "--json"}, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("code %d %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"significant_95": false`) {
		t.Fatal(stdout.String())
	}
}

func TestHarnessAndSessionCLI(t *testing.T) {
	t.Setenv("SDF_RECALL_API_KEY", "test-secret-value-not-printed")
	t.Setenv("TOKENROUTER_API_KEY", "")
	var stdout, stderr strings.Builder
	code := RunCLI(context.Background(), []string{"--harness", "autolink", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatal(stderr.String())
	}
	var rep recall.Report
	if err := json.Unmarshal([]byte(stdout.String()), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Pipeline != "skill-only+autolink" || rep.Links.Hits != 0 || rep.Decisions.Labeled != 7 {
		t.Fatalf("%+v", rep)
	}
	if strings.Contains(stdout.String(), "test-secret-value-not-printed") || strings.Contains(stderr.String(), "test-secret-value-not-printed") {
		t.Fatal("harness printed the key")
	}
	if code := RunCLI(context.Background(), []string{"--harness", "nope"}, &stdout, &stderr); code != 2 {
		t.Fatalf("bad harness %d", code)
	}

	db := filepath.Join(t.TempDir(), "sdf-telemetry.sqlite")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	st.KeepContent(func(record.Record) bool { return true })
	if _, err := st.Insert([]record.Record{{
		Signal: "logs", SessionID: record.Str("sess"), Name: record.Str("recall.turn"),
		TimeUnixNano: record.Int64(5_000), Body: record.Str("Use WAL mode for the store."),
		Attributes: map[string]any{"event.name": "recall.turn"}, Resource: map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Add(st, decision.RecordInput{
		ID: "use-wal", Statement: "Use WAL mode for the store.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Link(st, decision.EdgeInput{
		Relation: decision.RelImplements,
		From:     decision.Endpoint{Kind: decision.KindSession, Ref: "sess"},
		To:       decision.Endpoint{Kind: decision.KindDecision, Ref: "use-wal"},
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	dir := filepath.Join(t.TempDir(), "sessions")
	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"--export-sessions", dir, "--db", db, "--content", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatal(stderr.String())
	}
	if strings.Contains(stdout.String(), "Use WAL") {
		t.Fatal("manifest included a body")
	}
	if !strings.Contains(stdout.String(), "do not commit") {
		t.Fatal(stdout.String())
	}
	body, err := os.ReadFile(filepath.Join(dir, "session-001.json"))
	if err != nil || !strings.Contains(string(body), "Use WAL mode for the store.") {
		t.Fatalf("case %s %v", body, err)
	}

	prev := proposeClientFromOpt
	proposeClientFromOpt = func(Options) (judge.Client, error) {
		return fixedProposal{}, nil
	}
	t.Cleanup(func() { proposeClientFromOpt = prev })

	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"--propose-sessions", dir, "--json", "--judge-base-url", "https://example.test/v1", "--judge-model", "model-under-test"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("propose %d %s", code, stderr.String())
	}
	if strings.Contains(stdout.String()+stderr.String(), "test-secret-value-not-printed") {
		t.Fatal("propose printed the key")
	}
	reviewPath := filepath.Join(dir, "review.json")
	file, err := corpus.ReadReviewFile(reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Sessions) != 1 || len(file.Sessions[0].Items) != 1 {
		t.Fatalf("%+v", file.Sessions)
	}
	file.Sessions[0].Review = "accept"
	file.Sessions[0].Items[0].Review = "accept"
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reviewPath, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"--score-review", reviewPath, "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatal(stderr.String())
	}
	var scored corpus.ScoreReport
	if err := json.Unmarshal([]byte(stdout.String()), &scored); err != nil {
		t.Fatal(err)
	}
	if scored.Reviewed != 1 || scored.Decisions.Hits != 1 || scored.Schema != corpus.SchemaReviewed {
		t.Fatalf("%+v", scored)
	}

	stdout.Reset()
	stderr.Reset()
	t.Setenv("SDF_RECALL_API_KEY", "")
	t.Setenv("TOKENROUTER_API_KEY", "vendor-key-must-not-be-read")
	code = RunCLI(context.Background(), []string{"--propose-sessions", dir, "--judge-base-url", "https://example.test/v1", "--judge-model", "model-under-test"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "SDF_RECALL_API_KEY") || strings.Contains(stderr.String(), "TOKENROUTER_API_KEY") {
		t.Fatalf("missing key %d %s", code, stderr.String())
	}
}

type fixedProposal struct{}

func (fixedProposal) Complete(context.Context, string, string) (string, error) {
	return `{"abstain":false,"reason":"The turn states the choice.","decisions":[{"id":"use-wal","statement":"Use WAL mode for the store.","status":"decision","reason":"The body says so."}],"links":[]}`, nil
}

func writeHarness(t *testing.T, path string, rep recall.Report) {
	t.Helper()
	body, err := rep.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
