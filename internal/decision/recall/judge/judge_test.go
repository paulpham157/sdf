package judge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision/recall"
)

func TestParseAndApplyRecordedReject(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "reject-paraphrase.response.txt"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	c := rejectCase()
	detHits := len(c.Deterministic.MatchedDecisions)
	out, err := Apply(c, v)
	if err != nil {
		t.Fatal(err)
	}
	if detHits != 0 {
		t.Fatalf("fixture deterministic hits %d", detHits)
	}
	if out.Decisions.Hits != 1 || out.Decisions.Labeled != 1 || !out.Decisions.RecallDefined || out.Decisions.Recall != 1 {
		t.Fatalf("judge decisions %+v", out.Decisions)
	}
	if out.Decisions.Precision != 1 || out.Links.Labeled != 0 || out.Links.RecallDefined {
		t.Fatalf("precision %+v links %+v", out.Decisions, out.Links)
	}
	if out.Classification.Label != "rejection_recorded" || out.CountsLabel != "rejection_recorded" || !out.Agrees {
		t.Fatalf("class %s counts %s agrees %v", out.Classification.Label, out.CountsLabel, out.Agrees)
	}
	if len(out.DecisionMatches) != 1 || out.DecisionMatches[0].RecordedID != "stay-sqlite" {
		t.Fatalf("matches %+v", out.DecisionMatches)
	}
	again, err := c.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(again), `"missed_decisions":["stay-on-sqlite"]`) {
		t.Fatalf("case rewritten: %s", again)
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	c := rejectCase()
	cases := []string{
		`not json`,
		`{"decision_matches":[],"link_matches":[]}`,
		`{"decision_matches":[],"link_matches":[],"classification":{"kind":"reject","label":"missing","reason":"None."}} extra`,
		`{"decision_matches":[],"link_matches":[],"classification":{"kind":"reject","label":"missing","reason":"None."},"extra":1}`,
		`{"decision_matches":[{"label_id":"nope","recorded_id":"stay-sqlite","relation":"paraphrase","reason":"No."}],"link_matches":[],"classification":{"kind":"reject","label":"rejection_recorded","reason":"Kept."}}`,
		`{"decision_matches":[{"label_id":"stay-on-sqlite","recorded_id":"stay-sqlite","relation":"same","reason":"Kept."}],"link_matches":[],"classification":{"kind":"reject","label":"rejection_recorded","reason":"Kept."}}`,
		`{"decision_matches":[],"link_matches":[],"classification":{"kind":"alignment","label":"matched","reason":"Done."}}`,
		`{"decision_matches":[],"link_matches":[],"classification":{"kind":"reject","label":"missing","reason":""}}`,
		"{\"decision_matches\":[],\"link_matches\":[],\"classification\":{\"kind\":\"reject\",\"label\":\"missing\",\"reason\":\"" + strings.Repeat("a", 401) + "\"}}",
	}
	for _, raw := range cases {
		v, err := Parse(raw)
		if err != nil {
			continue
		}
		if _, err := Apply(c, v); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestManyToManyLinkMatch(t *testing.T) {
	c := manyCase()
	raw := `{
	  "decision_matches":[{"label_id":"pure-go","recorded_id":"pure-go-driver","relation":"paraphrase","reason":"Both keep the driver pure Go."}],
	  "link_matches":[{"commit":"5555555555555555555555555555555555555555","label_decision":"pure-go","recorded_decision":"pure-go-driver","reason":"The same commit implements the paraphrased decision."}],
	  "classification":{"kind":"many_to_many","label":"complete","reason":"Both labeled links are present."}
	}`
	v, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Apply(c, v)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Deterministic.MatchedDecisions) != 1 || len(c.Deterministic.MissedLinks) != 1 {
		t.Fatalf("deterministic changed %+v", c.Deterministic)
	}
	if out.Decisions.Hits != 2 || out.Links.Hits != 2 || out.Links.Recall != 1 {
		t.Fatalf("judge %+v %+v", out.Decisions, out.Links)
	}
	if out.CountsLabel != "complete" || !out.Agrees {
		t.Fatalf("counts %s agrees %v", out.CountsLabel, out.Agrees)
	}
	v.Classification.Label = "partial"
	out, err = Apply(c, v)
	if err != nil {
		t.Fatal(err)
	}
	if out.Agrees || out.Links.Hits != 2 || out.Classification.Label != "partial" {
		t.Fatalf("disagreement dropped hits: %+v", out)
	}
}

func TestCrossedClassFromLeftoverLink(t *testing.T) {
	c := manyCase()
	c.Deterministic.FalseLinks = append(c.Deterministic.FalseLinks, "commit:6666666666666666666666666666666666666666 decision:use-wal")
	c.Recorded.Links = append(c.Recorded.Links, RecordedLink{Commit: "6666666666666666666666666666666666666666", Decision: "use-wal"})
	raw := `{"decision_matches":[{"label_id":"pure-go","recorded_id":"pure-go-driver","relation":"paraphrase","reason":"Both keep the driver pure Go."}],"link_matches":[{"commit":"5555555555555555555555555555555555555555","label_decision":"pure-go","recorded_decision":"pure-go-driver","reason":"Same commit."}],"classification":{"kind":"many_to_many","label":"crossed","reason":"An extra commit is linked to the wrong decision."}}`
	v, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Apply(c, v)
	if err != nil {
		t.Fatal(err)
	}
	if out.CountsLabel != "crossed" || out.Links.Hits != 2 {
		t.Fatalf("counts %s hits %d", out.CountsLabel, out.Links.Hits)
	}
}

func TestCacheSkipsSecondCall(t *testing.T) {
	dir := t.TempDir()
	cache, err := OpenCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	client := &scriptClient{text: string(mustRead(t, "reject-paraphrase.response.txt"))}
	runner := &Cached{Client: client, Cache: cache, Model: DefaultModel, Provider: "openai"}
	c := rejectCase()
	first, err := runner.Judge(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if first.CacheHit || first.Decisions.Hits != 1 || client.calls != 1 {
		t.Fatalf("first %+v calls %d", first, client.calls)
	}
	if !strings.Contains(client.lastSystem, PromptVersion) {
		t.Fatal("system prompt missing rubric id")
	}
	second, err := runner.Judge(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if !second.CacheHit || client.calls != 1 || second.Decisions.Hits != 1 {
		t.Fatalf("second hit %v calls %d", second.CacheHit, client.calls)
	}
	c.Recorded.Decisions[0].Statement = "Stay with SQLite for the collector store."
	third, err := runner.Judge(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if third.CacheHit || client.calls != 2 {
		t.Fatalf("changed case reused cache calls %d hit %v", client.calls, third.CacheHit)
	}
	key := cacheKey("openai", DefaultModel, mustJSON(t, rejectCase()))
	if err := os.WriteFile(filepath.Join(dir, key+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	client.calls = 0
	got, err := runner.Judge(context.Background(), rejectCase())
	if err != nil {
		t.Fatal(err)
	}
	if got.CacheHit || client.calls != 1 {
		t.Fatalf("corrupt cache hit %v calls %d", got.CacheHit, client.calls)
	}
}

func TestInvalidResponseIsNotCached(t *testing.T) {
	cache, err := OpenCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client := &scriptClient{text: "nope"}
	runner := &Cached{Client: client, Cache: cache, Model: DefaultModel, Provider: "openai"}
	out, err := runner.Judge(context.Background(), rejectCase())
	if err != nil {
		t.Fatal(err)
	}
	if !out.Invalid || out.Decisions.Hits != 0 || out.InvalidReason == "" {
		t.Fatalf("%+v", out)
	}
	entries, err := os.ReadDir(cache.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			t.Fatalf("cached invalid %s", e.Name())
		}
	}
}

func TestOpenAIAndAnthropicClients(t *testing.T) {
	const key = "sk-judge-test-key"
	var gotPath, gotAuth, gotVersion string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if r.Header.Get("x-api-key") != "" {
			gotAuth = r.Header.Get("x-api-key")
		}
		gotVersion = r.Header.Get("anthropic-version")
		b, _ := io.ReadAll(r.Body)
		gotBody = map[string]any{}
		_ = json.Unmarshal(b, &gotBody)
		if strings.Contains(r.URL.String(), key) {
			t.Errorf("key in URL")
		}
		verdict := `{"decision_matches":[],"link_matches":[],"classification":{"kind":"reject","label":"missing","reason":"None stored."}}`
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "application/json")
			body, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"content": []any{map[string]any{"text": verdict}}},
				}},
			})
			_, _ = w.Write(body)
			return
		}
		if r.URL.Path == "/v1/messages" {
			body, _ := json.Marshal(map[string]any{
				"content": []any{map[string]any{"type": "text", "text": verdict}},
			})
			_, _ = w.Write(body)
			return
		}
		http.Error(w, "leak "+key, http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)

	openai, err := NewClient(Config{Provider: "openai", BaseURL: srv.URL + "/v1", Model: "model-under-test", APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	text, err := openai.Complete(context.Background(), "sys", "user")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer "+key {
		t.Fatalf("path %s auth %s", gotPath, gotAuth)
	}
	if gotBody["temperature"] != float64(0) || gotBody["seed"] != float64(284) {
		t.Fatalf("body %+v", gotBody)
	}
	format, _ := gotBody["response_format"].(map[string]any)
	if format["type"] != "json_object" {
		t.Fatalf("format %+v", gotBody["response_format"])
	}
	if !strings.Contains(text, `"label":"missing"`) {
		t.Fatal(text)
	}

	anth, err := NewClient(Config{Provider: "anthropic", BaseURL: srv.URL, Model: "model-under-test", APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := anth.Complete(context.Background(), "sys", "user"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/messages" || gotAuth != key || gotVersion != "2023-06-01" {
		t.Fatalf("path %s auth set %v version %s", gotPath, gotAuth == key, gotVersion)
	}

	bad, err := NewClient(Config{Provider: "openai", BaseURL: srv.URL + "/missing", Model: "model-under-test", APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	_, err = bad.Complete(context.Background(), "sys", "user")
	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatal(err)
	}
	if _, err := NewClient(Config{Provider: "openai", BaseURL: "https://example.test/v1", APIKey: ""}); err == nil {
		t.Fatal("empty key")
	}
	if _, err := NewClient(Config{Provider: "openai", BaseURL: "http://example.com/v1", APIKey: key}); err == nil {
		t.Fatal("public http")
	}
	if DefaultKeyEnv != "SDF_RECALL_API_KEY" {
		t.Fatalf("default judge key env %q", DefaultKeyEnv)
	}
	if DefaultOpenAIBase != "" || DefaultAnthropicBase != "" || DefaultModel != "" {
		t.Fatalf("vendor default still set: openai %q anthropic %q model %q", DefaultOpenAIBase, DefaultAnthropicBase, DefaultModel)
	}
}

func TestEmptyBaseOrModelDoesNotFillVendor(t *testing.T) {
	const key = "judge-test-key"
	if _, err := NewClient(Config{Provider: "openai", APIKey: key}); err == nil || strings.Contains(err.Error(), "tokenrouter") {
		t.Fatalf("empty base fell back to a vendor: %v", err)
	}
	if _, err := NewClient(Config{Provider: "anthropic", APIKey: key}); err == nil || strings.Contains(err.Error(), "tokenrouter") {
		t.Fatalf("empty anthropic base fell back to a vendor: %v", err)
	}
	if _, err := NewClient(Config{Provider: "openai", BaseURL: "https://example.test/v1", APIKey: key}); err == nil {
		t.Fatal("empty model id was filled from a baked-in model")
	}
}

type scriptClient struct {
	text       string
	calls      int
	lastSystem string
	lastUser   string
}

func (s *scriptClient) Complete(_ context.Context, system, user string) (string, error) {
	s.calls++
	s.lastSystem = system
	s.lastUser = user
	return s.text, nil
}

func rejectCase() Case {
	c := Case{
		Scenario: "reject",
		Labels: recall.Labels{
			Decisions: []recall.LabeledDecision{{
				ID: "stay-on-sqlite", Statement: "Keep the collector store in SQLite.", Status: "decision",
			}},
		},
		Recorded: Recorded{
			Decisions: []RecordedDecision{{
				ID: "stay-sqlite", Statement: "The collector store stays on SQLite.", Status: "decision",
			}},
		},
		Deterministic: Deterministic{
			MissedDecisions: []string{"stay-on-sqlite"},
			FalseDecisions:  []string{"stay-sqlite"},
		},
	}
	c.normalize()
	return c
}

func manyCase() Case {
	shaA := "4444444444444444444444444444444444444444"
	shaB := "5555555555555555555555555555555555555555"
	c := Case{
		Scenario: "many-to-many",
		Labels: recall.Labels{
			Decisions: []recall.LabeledDecision{
				{ID: "use-wal", Statement: "Use WAL mode for the store.", Status: "decision"},
				{ID: "pure-go", Statement: "Keep the SQLite driver pure Go.", Status: "decision"},
			},
			Links: []recall.LabeledLink{
				{Commit: shaA, Decision: "use-wal"},
				{Commit: shaB, Decision: "pure-go"},
			},
		},
		Recorded: Recorded{
			Decisions: []RecordedDecision{
				{ID: "use-wal", Statement: "Use WAL mode for the store.", Status: "decision"},
				{ID: "pure-go-driver", Statement: "The SQLite driver stays pure Go.", Status: "decision"},
			},
			Links: []RecordedLink{
				{Commit: shaA, Decision: "use-wal"},
				{Commit: shaB, Decision: "pure-go-driver"},
			},
		},
		Deterministic: Deterministic{
			MatchedDecisions: []recall.IDPair{{LabelID: "use-wal", RecordedID: "use-wal"}},
			MissedDecisions:  []string{"pure-go"},
			FalseDecisions:   []string{"pure-go-driver"},
			MissedLinks:      []string{linkText(shaB, "pure-go")},
			FalseLinks:       []string{linkText(shaB, "pure-go-driver")},
		},
	}
	c.normalize()
	return c
}

func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustJSON(t *testing.T, c Case) []byte {
	t.Helper()
	b, err := c.JSON()
	if err != nil {
		t.Fatal(err)
	}
	return b
}
