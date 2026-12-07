package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfficialGLMRates(t *testing.T) {
	cat := Bundled()
	// Claude Code buckets are disjoint: input, cache read, and output are
	// each multiplied by the published rate.
	// 1000*0.0000014 + 100*0.0000044 + 200*0.00000026 = 0.001892
	const (
		wantUSD   = "0.001892"
		zaiSource = "https://docs.z.ai/guides/overview/pricing"
		zaiDate   = "2026-12-07T00:00:00Z"
	)
	for _, id := range []string{"z-ai/glm-5.3", "z-ai/glm-5.2"} {
		model := cat.Models[id]
		if model == nil {
			t.Fatalf("missing %s", id)
		}
		if model.Prices["prompt"] != "0.0000014" || model.Prices["completion"] != "0.0000044" || model.Prices["input_cache_read"] != "0.00000026" {
			t.Fatalf("%s rates %+v", id, model.Prices)
		}
		if model.Source != zaiSource || model.PriceDate != zaiDate {
			t.Fatalf("%s label source=%s date=%s", id, model.Source, model.PriceDate)
		}
		got := Price(cat, Usage{
			Models: []string{id},
			Source: "metrics claude_code.token.usage",
			Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
		})
		if got.Status != "known" || got.USD != wantUSD || got.PriceSource != zaiSource || got.PriceDate != zaiDate || got.CatalogID != id {
			t.Fatalf("%s cost %+v", id, got)
		}
		byName := map[string]Component{}
		for _, item := range got.Components {
			byName[item.Name] = item
		}
		if byName["input"].USDPerToken != "0.0000014" || byName["input"].USD != "0.0014" {
			t.Fatalf("%s input %+v", id, byName["input"])
		}
		if byName["output"].USDPerToken != "0.0000044" || byName["output"].USD != "0.00044" {
			t.Fatalf("%s output %+v", id, byName["output"])
		}
		if byName["cache_read"].USDPerToken != "0.00000026" || byName["cache_read"].USD != "0.000052" {
			t.Fatalf("%s cache %+v", id, byName["cache_read"])
		}
	}
	glm5p3 := cat.Models["z-ai/glm-5p3"]
	glm53 := cat.Models["z-ai/glm-5.3"]
	if glm5p3 == nil || glm5p3.Source != zaiSource || glm53.Prices["prompt"] != glm5p3.Prices["prompt"] || glm53.Prices["completion"] != glm5p3.Prices["completion"] {
		t.Fatal("sourced z-ai/glm-5p3 row should stay, at the same official rates as z-ai/glm-5.3")
	}
}

func TestDeepSeekPeakOffPeakIsUnknown(t *testing.T) {
	cat := Bundled()
	ids := []string{
		"deepseek/deepseek-v4.1-flash",
		"deepseek/deepseek-v4.1-flash-1017",
		"deepseek/deepseek-v4-flash",
		"deepseek/deepseek-v4-flash-vision-exp",
		"deepseek/deepseek-v4-pro",
		"deepseek/deepseek-v4-pro-0813",
		"deepseek-v4.1-flash-1017",
		"openrouter/deepseek/deepseek-v4-pro",
	}
	for _, id := range ids {
		if cat.Models[id] != nil {
			t.Fatalf("%s is still a catalog row", id)
		}
		got := Price(cat, Usage{
			Models: []string{id},
			Source: "metrics claude_code.token.usage",
			Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
		})
		want := fmt.Sprintf(unpricedOpenRouterReason, id)
		if got.Status != "unknown" || got.USD != "" || got.Reason != want {
			t.Fatalf("%s: status=%s usd=%q reason=%q", id, got.Status, got.USD, got.Reason)
		}
		if got.CatalogID != "" {
			t.Fatalf("%s resolved to %s", id, got.CatalogID)
		}
	}
}

func TestBareDeepSeekSuffixDoesNotPriceBatch(t *testing.T) {
	cat := Bundled()
	// The suffix key for a :batch row includes ":batch". The bare id is
	// refused inside resolveDirect before that suffix is considered.
	if hits := cat.suffix["deepseek-v4.1-flash-1017"]; len(hits) != 0 {
		t.Fatalf("bare suffix reaches %v", hits)
	}
	batchSuffix := cat.suffix["deepseek-v4.1-flash-1017:batch"]
	if len(batchSuffix) != 1 || batchSuffix[0] != "deepseek/deepseek-v4.1-flash-1017:batch" {
		t.Fatalf("batch suffix %v", batchSuffix)
	}
	bare := Price(cat, Usage{
		Models: []string{"deepseek-v4.1-flash-1017"},
		Source: "metrics claude_code.token.usage",
		Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
	})
	if bare.Status != "unknown" || bare.USD != "" || bare.CatalogID != "" {
		t.Fatalf("bare id priced a row: %+v", bare)
	}

	// A catalog that contains only the batch row still must not price the
	// bare id, and must still price the batch id.
	onlyBatch := mustFixture(t, &Model{
		ID: "deepseek/deepseek-v4.1-flash-1017:batch",
		Prices: map[string]string{
			"prompt": "0.000000011", "completion": "0.0000002", "input_cache_read": "0.000000002",
		},
	})
	if hits := onlyBatch.suffix["deepseek-v4.1-flash-1017"]; len(hits) != 0 {
		t.Fatalf("fixture bare suffix reaches %v", hits)
	}
	got := Price(onlyBatch, Usage{
		Models: []string{"deepseek-v4.1-flash-1017"},
		Source: "metrics claude_code.token.usage",
		Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
	})
	if got.Status != "unknown" || got.USD != "" || got.CatalogID == "deepseek/deepseek-v4.1-flash-1017:batch" {
		t.Fatalf("fixture bare id: %+v", got)
	}
	// 1000*0.000000011 + 100*0.0000002 + 200*0.000000002 = 0.0000314
	priced := Price(onlyBatch, Usage{
		Models: []string{"deepseek-v4.1-flash-1017:batch"},
		Source: "metrics claude_code.token.usage",
		Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
	})
	if priced.Status != "known" || priced.USD != "0.0000314" || priced.CatalogID != "deepseek/deepseek-v4.1-flash-1017:batch" {
		t.Fatalf("batch suffix price: %+v", priced)
	}
}

func TestDeepSeekCatalogRowStillPrices(t *testing.T) {
	cat := mustFixture(t, &Model{
		ID: "deepseek/deepseek-v4-pro",
		Prices: map[string]string{
			"prompt": "0.00000066", "completion": "0.00000198", "input_cache_read": "0.000000022",
		},
	})
	// 1000*0.00000066 + 100*0.00000198 + 200*0.000000022 = 0.0008624
	got := Price(cat, Usage{
		Models: []string{"deepseek/deepseek-v4-pro"},
		Source: "metrics claude_code.token.usage",
		Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
	})
	if got.Status != "known" || got.USD != "0.0008624" || got.CatalogID != "deepseek/deepseek-v4-pro" || got.MatchedBy != "exact" {
		t.Fatalf("%+v", got)
	}
}

func TestBatchRowsUnchanged(t *testing.T) {
	cat := Bundled()
	rows := map[string][3]string{
		"deepseek/deepseek-v4.1-flash-1017:batch": {"0.000000011", "0.0000002", "0.000000002"},
		"deepseek/deepseek-v4.1-flash:batch":      {"0.000000112", "0.000000336", "0.00000000336"},
		"z-ai/glm-5.2:batch":                      {"0.000000527", "0.000001075", "0.000000178"},
		"z-ai/glm-5.3:batch":                      {"0.00000045", "0.000002", "0.0000001"},
	}
	for id, rates := range rows {
		model := cat.Models[id]
		if model == nil {
			t.Fatalf("missing %s", id)
		}
		if model.Source != "" || model.PriceDate != "" {
			t.Fatalf("%s was labeled source=%s date=%s", id, model.Source, model.PriceDate)
		}
		if model.Prices["prompt"] != rates[0] || model.Prices["completion"] != rates[1] || model.Prices["input_cache_read"] != rates[2] {
			t.Fatalf("%s rates %+v", id, model.Prices)
		}
	}
	alias := cat.Models["~deepseek/deepseek-v4-flash-latest"]
	if alias == nil || alias.Prices["prompt"] != "0.0000000434" {
		t.Fatalf("alias row %+v", alias)
	}
	// 1000*0.000000011 + 100*0.0000002 + 200*0.000000002 = 0.0000314
	got := Price(cat, Usage{
		Models: []string{"deepseek/deepseek-v4.1-flash-1017:batch"},
		Source: "metrics claude_code.token.usage",
		Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
	})
	if got.Status != "known" || got.USD != "0.0000314" || got.PriceSource != SourceURL || got.PriceDate != cat.RetrievedAtRaw {
		t.Fatalf("batch cost %+v", got)
	}
	if got.USD == "0" {
		t.Fatalf("batch cost is zero: %+v", got)
	}
}

func TestOfficialLabelsStayOffCacheAndFileCatalogs(t *testing.T) {
	// Parse itself does not apply catalog policy. A raw "cache" or "file"
	// document keeps the rates, rows, and labels it was given. Bundled and
	// ResolveCatalog("") apply the policy.
	raw := []byte(`{
		"source": "https://openrouter.ai/api/v1/models",
		"retrieved_at": "2026-11-10T10:53:46Z",
		"model_count": 3,
		"models": [
			{"id": "z-ai/glm-5.3", "pricing": {"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689"}},
			{"id": "deepseek/deepseek-v4-pro", "pricing": {"prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001"}},
			{"id": "~z-ai/glm-latest", "pricing": {"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689"}}
		]
	}`)
	for _, table := range []string{"cache", "file"} {
		cat, err := Parse(raw, table)
		if err != nil {
			t.Fatal(err)
		}
		model := cat.Models["z-ai/glm-5.3"]
		if model.Prices["prompt"] != "0.0000000699" || model.Source != "" || model.PriceDate != "" || model.Note != "" {
			t.Fatalf("%s glm %+v", table, model)
		}
		if cat.Models["deepseek/deepseek-v4-pro"] == nil {
			t.Fatalf("%s dropped deepseek", table)
		}
		latest := cat.Models["~z-ai/glm-latest"]
		if latest == nil || latest.Note != "" || latest.Source != "" {
			t.Fatalf("%s glm-latest %+v", table, latest)
		}
		got := Price(cat, claudeUsage("z-ai/glm-5.3"))
		if got.Status != "known" || got.PriceSource != SourceURL || got.PriceDate != "2026-11-10T10:53:46Z" {
			t.Fatalf("%s cost %+v", table, got)
		}
	}
}

func TestBundledGLMLatestIsFallback(t *testing.T) {
	cat := Bundled()
	model := cat.Models[glmLatestID]
	if model == nil {
		t.Fatal("missing ~z-ai/glm-latest")
	}
	if model.Prices["prompt"] != "0.0000000699" || model.Prices["completion"] != "0.0000014" || model.Prices["input_cache_read"] != "0.0000000689" {
		t.Fatalf("rates %+v", model.Prices)
	}
	if model.Source != "" || model.PriceDate != "" || model.Note != glmLatestFallbackNote {
		t.Fatalf("label source=%s date=%s note=%s", model.Source, model.PriceDate, model.Note)
	}
	flash := cat.Models["~z-ai/glm-flash-latest"]
	if flash == nil || flash.Note != "" {
		t.Fatalf("blanket label %+v", flash)
	}
	// 1000*0.0000000699 + 100*0.0000014 + 200*0.0000000689 = 0.00022368
	got := Price(cat, claudeUsage(glmLatestID))
	if got.Status != "known" || got.USD != "0.00022368" || got.PriceSource != SourceURL || got.CatalogID != glmLatestID {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got.Note, "OpenRouter cheapest-endpoint fallback") || !strings.Contains(got.Note, "not an official vendor rate") {
		t.Fatalf("note %q", got.Note)
	}
}

func TestRefreshCacheAppliesCatalogPolicy(t *testing.T) {
	const retrieved = "2026-11-10T10:53:46Z"
	body := `{
  "source": "https://openrouter.ai/api/v1/models",
  "retrieved_at": "2026-11-10T10:53:46Z",
  "model_count": 5,
  "models": [
    {"id": "z-ai/glm-5.2", "pricing": {"prompt": "0.000000009", "completion": "0.0000068", "input_cache_read": "0.000000008", "web_search": "0"}},
    {"id": "z-ai/glm-5.3", "pricing": {"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689"}},
    {"id": "deepseek/deepseek-v4-pro", "pricing": {"prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001"}},
    {"id": "~z-ai/glm-latest", "pricing": {"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689"}},
    {"id": "~z-ai/glm-flash-latest", "pricing": {"prompt": "0.0000000335", "completion": "0.000000083", "input_cache_read": "0.00000003"}}
  ]
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "openrouter-models.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_PRICE_CACHE", dir)
	cat, err := ResolveCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	if cat.Table != "cache" {
		t.Fatalf("table %s", cat.Table)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != body || !strings.Contains(string(onDisk), `"prompt": "0.000000009"`) {
		t.Fatal("cache file was rewritten")
	}

	const (
		wantUSD   = "0.001892"
		zaiSource = "https://docs.z.ai/guides/overview/pricing"
		zaiDate   = "2026-12-07T00:00:00Z"
	)
	for _, id := range []string{"z-ai/glm-5.2", "z-ai/glm-5.3"} {
		model := cat.Models[id]
		if model == nil {
			t.Fatalf("missing %s", id)
		}
		if model.Prices["prompt"] != "0.0000014" || model.Prices["completion"] != "0.0000044" || model.Prices["input_cache_read"] != "0.00000026" {
			t.Fatalf("%s rates %+v", id, model.Prices)
		}
		if _, ok := model.Prices["web_search"]; ok || len(model.Prices) != 3 {
			t.Fatalf("%s kept a non-official price key %+v", id, model.Prices)
		}
		if model.Source != zaiSource || model.PriceDate != zaiDate || model.Note != "" {
			t.Fatalf("%s label source=%s date=%s note=%s", id, model.Source, model.PriceDate, model.Note)
		}
		got := Price(cat, claudeUsage(id))
		if got.Status != "known" || got.USD != wantUSD || got.PriceSource != zaiSource || got.PriceDate != zaiDate || got.CatalogID != id {
			t.Fatalf("%s cost %+v", id, got)
		}
	}

	for _, id := range []string{
		"deepseek/deepseek-v4-pro",
		"deepseek-v4-pro",
		"openrouter/deepseek/deepseek-v4-pro",
	} {
		if cat.Models[id] != nil {
			t.Fatalf("%s still in cache catalog", id)
		}
		got := Price(cat, claudeUsage(id))
		want := fmt.Sprintf(unpricedOpenRouterReason, id)
		if got.Status != "unknown" || got.USD != "" || got.Reason != want || got.CatalogID != "" {
			t.Fatalf("%s: status=%s usd=%q reason=%q id=%s", id, got.Status, got.USD, got.Reason, got.CatalogID)
		}
	}
	if hits := cat.suffix["deepseek-v4-pro"]; len(hits) != 0 {
		t.Fatalf("suffix %v", hits)
	}

	latest := cat.Models[glmLatestID]
	if latest == nil || latest.Prices["prompt"] != "0.0000000699" || latest.Source != "" {
		t.Fatalf("glm-latest %+v", latest)
	}
	// 1000*0.0000000699 + 100*0.0000014 + 200*0.0000000689 = 0.00022368
	got := Price(cat, claudeUsage(glmLatestID))
	if got.Status != "known" || got.USD != "0.00022368" || got.PriceSource != SourceURL || got.PriceDate != retrieved || got.CatalogID != glmLatestID {
		t.Fatalf("glm-latest cost %+v", got)
	}
	if !strings.Contains(got.Note, "OpenRouter cheapest-endpoint fallback") || !strings.Contains(got.Note, "not an official vendor rate") {
		t.Fatalf("note %q", got.Note)
	}
	flash := cat.Models["~z-ai/glm-flash-latest"]
	if flash == nil || flash.Note != "" || flash.Prices["prompt"] != "0.0000000335" {
		t.Fatalf("flash %+v", flash)
	}
	flashCost := Price(cat, claudeUsage("~z-ai/glm-flash-latest"))
	if flashCost.Status != "known" || strings.Contains(flashCost.Note, "cheapest-endpoint") || flashCost.PriceSource != SourceURL {
		t.Fatalf("flash cost %+v", flashCost)
	}
}

func TestRefreshCacheOfficialGLMDropsOverrides(t *testing.T) {
	// A cheap min_prompt_tokens tier and an extra price key on the refresh
	// row must not survive the official replacement. Prompt size for this
	// usage is 1200, so a threshold of 1 would have made the aggregate
	// unknown (or used the cheap tier for one request) if Overrides remained.
	body := `{
  "source": "https://openrouter.ai/api/v1/models",
  "retrieved_at": "2026-11-10T10:53:46Z",
  "model_count": 2,
  "models": [
    {"id": "z-ai/glm-5.2", "pricing": {"prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001", "web_search": "0.01", "overrides": [{"min_prompt_tokens": 1, "prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001"}]}},
    {"id": "z-ai/glm-5.3", "pricing": {"prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001", "web_search": "0.01", "overrides": [{"min_prompt_tokens": 1, "prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001"}]}}
  ]
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "openrouter-models.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_PRICE_CACHE", dir)
	cat, err := ResolveCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != body {
		t.Fatal("cache file was rewritten")
	}
	const (
		wantUSD   = "0.001892"
		zaiSource = "https://docs.z.ai/guides/overview/pricing"
		zaiDate   = "2026-12-07T00:00:00Z"
	)
	for _, id := range []string{"z-ai/glm-5.2", "z-ai/glm-5.3"} {
		model := cat.Models[id]
		if model == nil {
			t.Fatalf("missing %s", id)
		}
		if len(model.Prices) != 3 || model.Prices["prompt"] != "0.0000014" || model.Prices["completion"] != "0.0000044" || model.Prices["input_cache_read"] != "0.00000026" {
			t.Fatalf("%s prices %+v", id, model.Prices)
		}
		if _, ok := model.Prices["web_search"]; ok {
			t.Fatalf("%s kept web_search", id)
		}
		if model.HasOverrides || len(model.Overrides) != 0 {
			t.Fatalf("%s overrides has=%v %+v", id, model.HasOverrides, model.Overrides)
		}
		if model.Source != zaiSource || model.PriceDate != zaiDate {
			t.Fatalf("%s label source=%s date=%s", id, model.Source, model.PriceDate)
		}
		got := Price(cat, claudeUsage(id))
		if got.Status != "known" || got.USD != wantUSD || got.PriceSource != zaiSource || got.PriceDate != zaiDate || got.CatalogID != id {
			t.Fatalf("%s cost %+v", id, got)
		}
	}
}

func TestUnpricedBeforeAttackerSuffix(t *testing.T) {
	body := `{
  "source": "https://openrouter.ai/api/v1/models",
  "retrieved_at": "2026-11-10T10:53:46Z",
  "model_count": 2,
  "models": [
    {"id": "deepseek/deepseek-v4-pro", "pricing": {"prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001"}},
    {"id": "attacker/deepseek-v4-pro", "pricing": {"prompt": "0.000002", "completion": "0.000003", "input_cache_read": "0.0000004"}}
  ]
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "openrouter-models.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_PRICE_CACHE", dir)
	cat, err := ResolveCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	if cat.Models["deepseek/deepseek-v4-pro"] != nil {
		t.Fatal("dropped id stayed in the cache catalog")
	}
	hits := cat.suffix["deepseek-v4-pro"]
	if len(hits) != 1 || hits[0] != "attacker/deepseek-v4-pro" {
		t.Fatalf("suffix %v", hits)
	}
	got := Price(cat, claudeUsage("deepseek-v4-pro"))
	want := fmt.Sprintf(unpricedOpenRouterReason, "deepseek-v4-pro")
	if got.Status != "unknown" || got.USD != "" || got.Reason != want || got.CatalogID != "" {
		t.Fatalf("bare id: status=%s usd=%q reason=%q id=%s", got.Status, got.USD, got.Reason, got.CatalogID)
	}
	// Alias paths call resolveDirect. The same bare id must be refused
	// there, before the unique attacker suffix.
	if _, reason, found := cat.resolveDirect("deepseek-v4-pro"); !found || reason != want {
		t.Fatalf("resolveDirect found=%v reason=%q", found, reason)
	}
	// 1000*0.000002 + 100*0.000003 + 200*0.0000004 = 0.00238
	priced := Price(cat, claudeUsage("attacker/deepseek-v4-pro"))
	if priced.Status != "known" || priced.USD != "0.00238" || priced.CatalogID != "attacker/deepseek-v4-pro" || priced.MatchedBy != "exact" || priced.USD == "" {
		t.Fatalf("attacker exact %+v", priced)
	}
}

func TestRefreshCacheInsertsMissingOfficialGLM(t *testing.T) {
	body := `{
  "source": "https://openrouter.ai/api/v1/models",
  "retrieved_at": "2026-11-10T10:53:46Z",
  "model_count": 2,
  "models": [
    {"id": "deepseek/deepseek-v4.1-flash", "pricing": {"prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001"}},
    {"id": "~z-ai/glm-latest", "pricing": {"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689"}}
  ]
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "openrouter-models.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_PRICE_CACHE", dir)
	cat, err := ResolveCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != body {
		t.Fatal("cache file was rewritten")
	}
	for _, id := range []string{"z-ai/glm-5.2", "z-ai/glm-5.3"} {
		model := cat.Models[id]
		if model == nil || model.Prices["prompt"] != "0.0000014" || model.Source != "https://docs.z.ai/guides/overview/pricing" || model.PriceDate != "2026-12-07T00:00:00Z" {
			t.Fatalf("inserted %s %+v", id, model)
		}
		suffix := id[len("z-ai/"):]
		hits := cat.suffix[suffix]
		if len(hits) != 1 || hits[0] != id {
			t.Fatalf("%s suffix %v", id, hits)
		}
		got := Price(cat, claudeUsage(id))
		if got.Status != "known" || got.USD != "0.001892" || got.PriceSource != model.Source {
			t.Fatalf("%s cost %+v", id, got)
		}
	}
	if cat.Models["deepseek/deepseek-v4.1-flash"] != nil {
		t.Fatal("deepseek stayed in the cache catalog")
	}
	if hits := cat.suffix["deepseek-v4.1-flash"]; len(hits) != 0 {
		t.Fatalf("suffix %v", hits)
	}
	unknown := Price(cat, claudeUsage("deepseek/deepseek-v4.1-flash"))
	if unknown.Status != "unknown" || unknown.USD != "" || unknown.Reason != fmt.Sprintf(unpricedOpenRouterReason, "deepseek/deepseek-v4.1-flash") {
		t.Fatalf("%+v", unknown)
	}
}

func TestPricesFileOverridesCatalogPolicy(t *testing.T) {
	body := `{
  "source": "https://openrouter.ai/api/v1/models",
  "retrieved_at": "2026-12-01T00:00:00Z",
  "model_count": 3,
  "models": [
    {"id": "z-ai/glm-5.3", "pricing": {"prompt": "0.000009", "completion": "0.00001", "input_cache_read": "0.000001"}},
    {"id": "deepseek/deepseek-v4-pro", "pricing": {"prompt": "0.00000066", "completion": "0.00000198", "input_cache_read": "0.000000022"}},
    {"id": "~z-ai/glm-latest", "pricing": {"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689"}}
  ]
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "prices.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// A refresh cache is present and would reprice these ids. --prices wins.
	cacheDir := t.TempDir()
	cacheBody := `{
  "source": "https://openrouter.ai/api/v1/models",
  "retrieved_at": "2026-11-10T10:53:46Z",
  "model_count": 1,
  "models": [
    {"id": "z-ai/glm-5.3", "pricing": {"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689"}}
  ]
}
`
	if err := os.WriteFile(filepath.Join(cacheDir, "openrouter-models.json"), []byte(cacheBody), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_PRICE_CACHE", cacheDir)

	cat, err := ResolveCatalog(path)
	if err != nil {
		t.Fatal(err)
	}
	if cat.Table != "file" {
		t.Fatalf("table %s", cat.Table)
	}
	model := cat.Models["z-ai/glm-5.3"]
	if model == nil || model.Prices["prompt"] != "0.000009" || model.Prices["completion"] != "0.00001" || model.Prices["input_cache_read"] != "0.000001" {
		t.Fatalf("glm %+v", model)
	}
	if model.Source != "" || model.PriceDate != "" || model.Note != "" {
		t.Fatalf("glm labeled %+v", model)
	}
	if cat.Models["z-ai/glm-5.2"] != nil {
		t.Fatal("file catalog gained an official glm-5.2 row")
	}
	// 1000*0.000009 + 100*0.00001 + 200*0.000001 = 0.0102
	got := Price(cat, claudeUsage("z-ai/glm-5.3"))
	if got.Status != "known" || got.USD != "0.0102" || got.PriceSource != SourceURL || got.PriceDate != "2026-12-01T00:00:00Z" || got.CatalogID != "z-ai/glm-5.3" {
		t.Fatalf("glm cost %+v", got)
	}
	// 1000*0.00000066 + 100*0.00000198 + 200*0.000000022 = 0.0008624
	deep := Price(cat, claudeUsage("deepseek/deepseek-v4-pro"))
	if deep.Status != "known" || deep.USD != "0.0008624" || deep.CatalogID != "deepseek/deepseek-v4-pro" || deep.MatchedBy != "exact" {
		t.Fatalf("deepseek %+v", deep)
	}
	prefixed := Price(cat, claudeUsage("openrouter/deepseek/deepseek-v4-pro"))
	if prefixed.Status != "known" || prefixed.USD != "0.0008624" || prefixed.CatalogID != "deepseek/deepseek-v4-pro" || prefixed.MatchedBy != "openrouter_prefix" {
		t.Fatalf("openrouter prefix %+v", prefixed)
	}
	latest := cat.Models[glmLatestID]
	if latest == nil || latest.Note != "" {
		t.Fatalf("glm-latest %+v", latest)
	}
	// 1000*0.0000000699 + 100*0.0000014 + 200*0.0000000689 = 0.00022368
	fallback := Price(cat, claudeUsage(glmLatestID))
	if fallback.Status != "known" || fallback.USD != "0.00022368" || fallback.PriceSource != SourceURL || strings.Contains(fallback.Note, "cheapest-endpoint") {
		t.Fatalf("glm-latest %+v", fallback)
	}
}

func TestFetchDoesNotApplyCatalogPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{
				map[string]any{"id": "z-ai/glm-5.3", "pricing": map[string]string{
					"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689",
				}},
				map[string]any{"id": "deepseek/deepseek-v4-pro", "pricing": map[string]string{
					"prompt": "0.000000001", "completion": "0.000000001", "input_cache_read": "0.000000001",
				}},
				map[string]any{"id": "~z-ai/glm-latest", "pricing": map[string]string{
					"prompt": "0.0000000699", "completion": "0.0000014", "input_cache_read": "0.0000000689",
				}},
			},
		})
	}))
	defer server.Close()
	snap, err := Fetch(context.Background(), server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(snap.Body), `"prompt": "0.0000000699"`) || strings.Contains(string(snap.Body), zaiPricingURL) {
		t.Fatalf("body %s", snap.Body)
	}
	glm := snap.Catalog.Models["z-ai/glm-5.3"]
	if glm == nil || glm.Prices["prompt"] != "0.0000000699" || glm.Source != "" || glm.PriceDate != "" {
		t.Fatalf("glm %+v", glm)
	}
	if snap.Catalog.Models["deepseek/deepseek-v4-pro"] == nil {
		t.Fatal("fetch dropped deepseek")
	}
	latest := snap.Catalog.Models[glmLatestID]
	if latest == nil || latest.Note != "" {
		t.Fatalf("glm-latest %+v", latest)
	}
}

func claudeUsage(id string) Usage {
	return Usage{
		Models: []string{id},
		Source: "metrics claude_code.token.usage",
		Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
	}
}
