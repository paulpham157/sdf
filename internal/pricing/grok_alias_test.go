package pricing

import (
	"fmt"
	"strings"
	"testing"
)

// grokModels20261207 is the `grok models` list from grok 2.0.13 with a
// Cursor login on 2026-12-07 (Asia/Singapore). The list is
// account/plan-specific.
var grokModels20261207 = []string{
	"default",
	"grok-4.7",
	"grok-4.6",
	"composer-2.5",
	"claude-opus-5-5",
	"claude-opus-5",
	"claude-opus-4-8",
	"gemini-4-neon",
	"gpt-6.2-sol",
	"gpt-6.1-sol",
	"gpt-6-sol",
	"gemini-4-carbon",
	"gemini-4-hydrogen",
	"gemini-4-argon",
	"gpt-5.6-sol",
	"gpt-5.5",
	"claude-fable-5-2",
	"gpt-6.2-astra",
	"gpt-6-astra",
	"claude-fable-5-1",
	"claude-fable-5",
	"grok-4.5",
	"gemini-3.8-flash",
	"muse-spark-1.3",
	"gpt-6.1-terra",
	"gpt-5.6-terra",
	"claude-sonnet-5-5",
	"muse-wonder-1.0",
	"claude-sonnet-5",
	"claude-sonnet-4-6",
	"gpt-5.3-codex",
	"claude-opus-4-7",
	"gpt-5.4",
	"claude-opus-4-6",
	"claude-opus-4-5",
	"gpt-5.2",
	"gpt-6-luna",
	"gpt-5.6-luna",
	"gemini-3.1-pro",
	"gpt-5.4-mini",
	"gpt-5.4-nano",
	"claude-haiku-5-5",
	"claude-haiku-4-5",
	"claude-sonnet-4-5",
	"gpt-5.1",
	"gemini-3-flash",
	"gemini-3.5-flash",
	"claude-sonnet-4",
	"gpt-5-mini",
	"gemini-2.5-flash",
	"kimi-k3",
	"kimi-k2.7-code",
	"glm-5.2",
	"glm-5p3",
	"glm-5p3-flash",
	"deepseek-v41-flash-1017",
}

func TestGrokModelsResolveOrAreUnpriced(t *testing.T) {
	cat := Bundled()
	var missing []string
	for _, id := range grokModels20261207 {
		m, reason := cat.Resolve(id)
		if _, unpriced := unpricedGrokIDs[id]; unpriced {
			if m.Model != nil || reason == "" {
				t.Errorf("%s: want unpriced reason, got catalog %v reason %q", id, modelID(m), reason)
			}
			continue
		}
		if m.Model == nil || reason != "" {
			missing = append(missing, id+": "+reason)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("unpriced and not in unpricedGrokIDs:\n%s", strings.Join(missing, "\n"))
	}
}

func TestGrokAliasDashVersions(t *testing.T) {
	cat := Bundled()
	cases := map[string]string{
		"claude-opus-5-5":   "anthropic/claude-opus-5.5",
		"claude-opus-4-8":   "anthropic/claude-opus-4.8",
		"claude-opus-4-7":   "anthropic/claude-opus-4.7",
		"claude-opus-4-6":   "anthropic/claude-opus-4.6",
		"claude-opus-4-5":   "anthropic/claude-opus-4.5",
		"claude-fable-5-2":  "anthropic/claude-fable-5.2",
		"claude-fable-5-1":  "anthropic/claude-fable-5.1",
		"claude-sonnet-5-5": "anthropic/claude-sonnet-5.5",
		"claude-sonnet-4-6": "anthropic/claude-sonnet-4.6",
		"claude-sonnet-4-5": "anthropic/claude-sonnet-4.5",
		"claude-haiku-5-5":  "anthropic/claude-haiku-5.5",
		"claude-haiku-4-5":  "anthropic/claude-haiku-4.5",
	}
	for reported, want := range cases {
		m, reason := cat.Resolve(reported)
		if reason != "" || m.Model == nil || m.Model.ID != want || m.By != "grok_alias" || m.Reported != reported {
			t.Errorf("%s: got id=%s by=%s reason=%q", reported, modelID(m), m.By, reason)
		}
	}
}

func TestGrokAliasExplicitTable(t *testing.T) {
	cat := Bundled()
	// Literal targets: do not range over grokAliases, which would compare
	// the map to itself and never fail if a target were pointed at the
	// wrong catalog row.
	cases := []struct {
		reported, catalog string
	}{
		{"muse-wonder-1.0", "meta/muse-wonder"},
		{"glm-5p3-flash", "z-ai/glm-5.3-flash"},
		{"gemini-3.1-pro", "google/gemini-3.1-pro-preview"},
		{"gemini-3-flash", "google/gemini-3-flash-preview"},
	}
	if len(cases) != len(grokAliases) {
		t.Fatalf("alias cases %d, grokAliases %d: add a literal row for each map entry", len(cases), len(grokAliases))
	}
	for _, tc := range cases {
		m, reason := cat.Resolve(tc.reported)
		if reason != "" || m.Model == nil || m.Model.ID != tc.catalog || m.By != "grok_alias" || m.Reported != tc.reported {
			t.Errorf("%s: got id=%s by=%s reported=%s reason=%q, want %s", tc.reported, modelID(m), m.By, m.Reported, reason, tc.catalog)
		}
	}
}

func TestAlreadyPricedGrokIDsKeepUniqueSuffix(t *testing.T) {
	cat := Bundled()
	cases := map[string]string{
		"grok-4.7":        "x-ai/grok-4.7",
		"claude-opus-5":   "anthropic/claude-opus-5",
		"claude-sonnet-5": "anthropic/claude-sonnet-5",
		"gpt-6.1-sol":     "openai/gpt-6.1-sol",
		"gemini-4-argon":  "google/gemini-4-argon",
		"muse-spark-1.3":  "meta/muse-spark-1.3",
		"glm-5.2":         "z-ai/glm-5.2",
	}
	for reported, want := range cases {
		m, reason := cat.Resolve(reported)
		if reason != "" || m.Model == nil || m.Model.ID != want || m.By != "unique_suffix" {
			t.Errorf("%s: got id=%s by=%s reason=%q", reported, modelID(m), m.By, reason)
		}
	}
	// Existing OpenRouter rates must not change.
	got := cat.Models["x-ai/grok-4.7"].Prices["prompt"]
	if got != "0.000002" {
		t.Fatalf("grok-4.7 prompt %s", got)
	}
	// z-ai/glm-5.2 and z-ai/glm-5.3 are the official Z.AI rates, the same
	// schedule as the sourced glm-5p3 row. glm-5.3 is not cheaper.
	glm := cat.Models["z-ai/glm-5.3"]
	if glm == nil || glm.Prices["prompt"] != "0.0000014" || glm.Prices["completion"] != "0.0000044" || glm.Prices["input_cache_read"] != "0.00000026" {
		t.Fatalf("bundled z-ai/glm-5.3: %+v", glm)
	}
	if cat.Models["z-ai/glm-5p3"] == nil || glm.Prices["prompt"] != cat.Models["z-ai/glm-5p3"].Prices["prompt"] {
		t.Fatal("glm-5.3 is priced apart from glm-5p3")
	}
}

func TestSourcedModelsUseOfficialRates(t *testing.T) {
	cat := Bundled()
	type rates struct {
		prompt, completion, cacheRead, cacheWrite, cacheWrite1h string
		overrideAt                                              int64
		overridePrompt, overrideCompletion                      string
		overrideCacheRead, overrideCacheWrite                   string
	}
	cases := []struct {
		reported, catalog, by, source string
		rates                         rates
		baseUSD, overrideUSD          string
	}{
		{
			reported: "gpt-6.2-sol", catalog: "openai/gpt-6.2-sol", by: "unique_suffix",
			source: "https://developers.openai.com/api/docs/models/gpt-6.2-sol",
			rates: rates{
				prompt: "0.000002", completion: "0.00001", cacheRead: "0.0000001", cacheWrite: "0.0000025",
				overrideAt: 272000, overridePrompt: "0.000004", overrideCompletion: "0.000015",
				overrideCacheRead: "0.0000002", overrideCacheWrite: "0.000005",
			},
			// 1000 input includes 200 cache_read + 50 cache_write: 750*0.000002 + 100*0.00001 + 200*0.0000001 + 50*0.0000025 = 0.002645
			baseUSD: "0.002645",
			// 272000 input, 1000 output: 272000*0.000004 + 1000*0.000015 = 1.103
			overrideUSD: "1.103",
		},
		{
			reported: "gpt-6.2-astra", catalog: "openai/gpt-6.2-astra", by: "unique_suffix",
			source: "https://developers.openai.com/api/docs/models/gpt-6.2-astra",
			rates: rates{
				prompt: "0.000008", completion: "0.00004", cacheRead: "0.0000004", cacheWrite: "0.00001",
				overrideAt: 272000, overridePrompt: "0.000016", overrideCompletion: "0.00006",
				overrideCacheRead: "0.0000008", overrideCacheWrite: "0.00002",
			},
			// 750*0.000008 + 100*0.00004 + 200*0.0000004 + 50*0.00001 = 0.01058
			baseUSD: "0.01058",
			// 272000*0.000016 + 1000*0.00006 = 4.412
			overrideUSD: "4.412",
		},
		{
			reported: "gemini-4-neon", catalog: "google/gemini-4-neon", by: "unique_suffix",
			source: "https://aistudio.google.com/docs/models/gemini-4-neon",
			rates:  rates{prompt: "0.000003", completion: "0.000015", cacheRead: "0.00000015"},
			// 800*0.000003 + 100*0.000015 + 200*0.00000015 = 0.00393 (no cache write)
			baseUSD: "0.00393",
		},
		{
			reported: "gemini-4-carbon", catalog: "google/gemini-4-carbon", by: "unique_suffix",
			source: "https://aistudio.google.com/docs/models/gemini-4-carbon",
			rates:  rates{prompt: "0.000004", completion: "0.00002", cacheRead: "0.0000002"},
			// 800*0.000004 + 100*0.00002 + 200*0.0000002 = 0.00524
			baseUSD: "0.00524",
		},
		{
			reported: "gemini-4-hydrogen", catalog: "google/gemini-4-hydrogen", by: "unique_suffix",
			source: "https://aistudio.google.com/docs/models/gemini-4-hydrogen",
			rates:  rates{prompt: "0.0000015", completion: "0.0000075", cacheRead: "0.000000075"},
			// 800*0.0000015 + 100*0.0000075 + 200*0.000000075 = 0.001965
			baseUSD: "0.001965",
		},
		{
			reported: "claude-sonnet-4", catalog: "anthropic/claude-sonnet-4", by: "unique_suffix",
			source: "https://platform.claude.com/docs/en/about-claude/pricing",
			rates: rates{
				prompt: "0.000003", completion: "0.000015", cacheRead: "0.0000003",
				cacheWrite: "0.00000375", cacheWrite1h: "0.000006",
			},
			// cache writes are omitted from Price() because 5m and 1h rates both exist
			// 800*0.000003 + 100*0.000015 + 200*0.0000003 = 0.00396
			baseUSD: "0.00396",
		},
		{
			reported: "glm-5p3", catalog: "z-ai/glm-5p3", by: "unique_suffix",
			source: "https://docs.z.ai/guides/overview/pricing",
			rates:  rates{prompt: "0.0000014", completion: "0.0000044", cacheRead: "0.00000026"},
			// 800*0.0000014 + 100*0.0000044 + 200*0.00000026 = 0.001612
			baseUSD: "0.001612",
		},
	}
	for _, tc := range cases {
		m, reason := cat.Resolve(tc.reported)
		if reason != "" || m.Model == nil || m.Model.ID != tc.catalog || m.By != tc.by {
			t.Errorf("%s: got id=%s by=%s reason=%q", tc.reported, modelID(m), m.By, reason)
			continue
		}
		if m.Model.Source != tc.source {
			t.Errorf("%s source %s, want %s", tc.reported, m.Model.Source, tc.source)
		}
		assertRate(t, tc.reported, m.Model.Prices, "prompt", tc.rates.prompt)
		assertRate(t, tc.reported, m.Model.Prices, "completion", tc.rates.completion)
		assertRate(t, tc.reported, m.Model.Prices, "input_cache_read", tc.rates.cacheRead)
		assertRate(t, tc.reported, m.Model.Prices, "input_cache_write", tc.rates.cacheWrite)
		assertRate(t, tc.reported, m.Model.Prices, "input_cache_write_1h", tc.rates.cacheWrite1h)
		if tc.rates.overrideAt == 0 {
			if m.Model.HasOverrides || len(m.Model.Overrides) != 0 {
				t.Errorf("%s: unexpected overrides %+v", tc.reported, m.Model.Overrides)
			}
		} else {
			if !m.Model.HasOverrides || len(m.Model.Overrides) != 1 || m.Model.Overrides[0].MinPromptTokens == nil || *m.Model.Overrides[0].MinPromptTokens != tc.rates.overrideAt {
				t.Errorf("%s: override threshold %+v, want %d", tc.reported, m.Model.Overrides, tc.rates.overrideAt)
			} else {
				ov := m.Model.Overrides[0].Prices
				assertRate(t, tc.reported+" override", ov, "prompt", tc.rates.overridePrompt)
				assertRate(t, tc.reported+" override", ov, "completion", tc.rates.overrideCompletion)
				assertRate(t, tc.reported+" override", ov, "input_cache_read", tc.rates.overrideCacheRead)
				assertRate(t, tc.reported+" override", ov, "input_cache_write", tc.rates.overrideCacheWrite)
			}
		}

		baseTokens := map[string]float64{"input": 1000, "output": 100, "cache_read": 200, "reasoning": 0}
		if tc.rates.cacheWrite != "" && tc.rates.cacheWrite1h == "" {
			baseTokens["cache_write"] = 50
		}
		got := Price(cat, Usage{Models: []string{tc.reported}, Source: "metrics grok_code.token.usage", Tokens: baseTokens})
		if got.Status != "known" || got.USD != tc.baseUSD || got.PriceSource != tc.source || got.CatalogID != tc.catalog {
			t.Errorf("%s base price %+v, want usd=%s source=%s", tc.reported, got, tc.baseUSD, tc.source)
		}

		if tc.rates.overrideAt == 0 {
			continue
		}
		req := map[string]float64{"input": float64(tc.rates.overrideAt), "output": 1000, "cache_read": 0, "reasoning": 0}
		over := Price(cat, Usage{
			Models:   []string{tc.reported},
			Source:   "metrics grok_code.token.usage",
			Tokens:   req,
			Requests: []map[string]float64{req},
		})
		if over.Status != "known" || over.USD != tc.overrideUSD {
			t.Errorf("%s override price %+v, want usd=%s", tc.reported, over, tc.overrideUSD)
		}
		if !strings.Contains(over.Note, "override") || !strings.Contains(over.Note, fmt.Sprintf("%d", tc.rates.overrideAt)) {
			t.Errorf("%s override note %q", tc.reported, over.Note)
		}
	}
}

func TestSourcedDoesNotReplaceExistingRow(t *testing.T) {
	cat := mustFixture(t, &Model{
		ID:     "openai/gpt-6.2-sol",
		Prices: map[string]string{"prompt": "9", "completion": "9"},
	})
	mergeSourced(cat)
	if cat.Models["openai/gpt-6.2-sol"].Prices["prompt"] != "9" {
		t.Fatal("sourced overwrite")
	}
	if cat.Models["google/gemini-4-neon"] == nil {
		t.Fatal("missing neon on a catalog that lacked it")
	}
	if cat.Models["z-ai/glm-5p3"] == nil {
		t.Fatal("missing glm-5p3 on a catalog that lacked it")
	}
}

func TestComposerDefaultAndDeepseekStayUnpricedUnlessCatalogHasThem(t *testing.T) {
	cat := Bundled()
	for _, id := range []string{"default", "composer-2.5", "deepseek-v41-flash-1017"} {
		m, reason := cat.Resolve(id)
		if m.Model != nil || !strings.Contains(reason, id) {
			t.Fatalf("%s: %+v %q", id, m, reason)
		}
	}
	if !strings.Contains(unpricedGrokIDs["composer-2.5"], "cursor.com/changelog/composer-2-5") {
		t.Fatal("composer reason should cite the source of the two published tiers")
	}
	if !strings.Contains(unpricedGrokIDs["deepseek-v41-flash-1017"], "api-docs.deepseek.com/quick_start/pricing") {
		t.Fatal("deepseek reason should cite the official peak/off-peak pricing page")
	}

	override := mustFixture(t,
		&Model{ID: "composer-2.5", Prices: map[string]string{"prompt": "0.000003", "completion": "0.000015"}},
		&Model{ID: "deepseek-v41-flash-1017", Prices: map[string]string{"prompt": "0.0000003", "completion": "0.0000012"}},
	)
	for _, id := range []string{"composer-2.5", "deepseek-v41-flash-1017"} {
		m, reason := override.Resolve(id)
		if reason != "" || m.Model == nil || m.By != "exact" {
			t.Fatalf("user catalog should win for %s: %+v %q", id, m, reason)
		}
	}
}

func TestDashVersionDoesNotRewriteDateSuffix(t *testing.T) {
	if got := dashVersionToDot("claude-sonnet-4-5-20250929"); got != "claude-sonnet-4-5-20250929" {
		t.Fatalf("got %s", got)
	}
	if got := dashVersionToDot("claude-opus-5-5"); got != "claude-opus-5.5" {
		t.Fatalf("got %s", got)
	}
	cat := Bundled()
	m, reason := cat.Resolve("claude-sonnet-4-5-20250929")
	if m.Model != nil || reason == "" {
		t.Fatalf("date-suffixed id should stay unknown: %+v %q", m, reason)
	}
}

func assertRate(t *testing.T, id string, prices map[string]string, key, want string) {
	t.Helper()
	got := prices[key]
	if want == "" {
		if _, ok := prices[key]; ok {
			t.Errorf("%s %s unexpectedly set to %s", id, key, got)
		}
		return
	}
	if got != want {
		t.Errorf("%s %s %s, want %s", id, key, got, want)
	}
}

func modelID(m Match) string {
	if m.Model == nil {
		return ""
	}
	return m.Model.ID
}
