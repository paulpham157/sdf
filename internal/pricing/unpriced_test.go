package pricing

import (
	"fmt"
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
	// The suffix key for a :batch row includes ":batch", so the bare id
	// misses resolveDirect and the unpriced map applies.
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
	raw := []byte(`{
		"source": "https://openrouter.ai/api/v1/models",
		"retrieved_at": "2026-11-10T10:53:46Z",
		"model_count": 1,
		"models": [{
			"id": "z-ai/glm-5.3",
			"pricing": {"prompt": "0.0000014", "completion": "0.0000044", "input_cache_read": "0.00000026"}
		}]
	}`)
	for _, table := range []string{"cache", "file"} {
		cat, err := Parse(raw, table)
		if err != nil {
			t.Fatal(err)
		}
		model := cat.Models["z-ai/glm-5.3"]
		if model.Source != "" || model.PriceDate != "" {
			t.Fatalf("%s labeled source=%s date=%s", table, model.Source, model.PriceDate)
		}
		got := Price(cat, Usage{
			Models: []string{"z-ai/glm-5.3"},
			Source: "metrics claude_code.token.usage",
			Tokens: map[string]float64{"input": 1000, "output": 100, "cacheRead": 200, "cacheCreation": 0},
		})
		if got.Status != "known" || got.PriceSource != SourceURL || got.PriceDate != "2026-11-10T10:53:46Z" {
			t.Fatalf("%s cost %+v", table, got)
		}
	}
}
