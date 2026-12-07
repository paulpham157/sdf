package pricing

import (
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
	for reported, want := range grokAliases {
		m, reason := cat.Resolve(reported)
		if reason != "" || m.Model == nil || m.Model.ID != want || m.By != "grok_alias" {
			t.Errorf("%s: got id=%s by=%s reason=%q, want %s", reported, modelID(m), m.By, reason, want)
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
}

func TestSourcedModelsUseOfficialRates(t *testing.T) {
	cat := Bundled()
	cases := []struct {
		reported, catalog, prompt, by, source string
	}{
		{"gpt-6.2-sol", "openai/gpt-6.2-sol", "0.000002", "unique_suffix", "https://developers.openai.com/api/docs/models/gpt-6.2-sol"},
		{"gpt-6.2-astra", "openai/gpt-6.2-astra", "0.000008", "unique_suffix", "https://developers.openai.com/api/docs/models/gpt-6.2-astra"},
		{"gemini-4-neon", "google/gemini-4-neon", "0.000003", "unique_suffix", "https://aistudio.google.com/docs/models/gemini-4-neon"},
		{"gemini-4-carbon", "google/gemini-4-carbon", "0.000004", "unique_suffix", "https://aistudio.google.com/docs/models/gemini-4-carbon"},
		{"gemini-4-hydrogen", "google/gemini-4-hydrogen", "0.0000015", "unique_suffix", "https://aistudio.google.com/docs/choosing-a-model"},
		{"claude-sonnet-4", "anthropic/claude-sonnet-4", "0.000003", "unique_suffix", "https://platform.claude.com/docs/en/about-claude/pricing"},
	}
	for _, tc := range cases {
		m, reason := cat.Resolve(tc.reported)
		if reason != "" || m.Model == nil || m.Model.ID != tc.catalog || m.By != tc.by {
			t.Errorf("%s: got id=%s by=%s reason=%q", tc.reported, modelID(m), m.By, reason)
			continue
		}
		if m.Model.Prices["prompt"] != tc.prompt {
			t.Errorf("%s prompt %s", tc.reported, m.Model.Prices["prompt"])
		}
		if m.Model.Source != tc.source {
			t.Errorf("%s source %s", tc.reported, m.Model.Source)
		}
		got := Price(cat, Usage{
			Models: []string{tc.reported},
			Source: "metrics grok_code.token.usage",
			Tokens: map[string]float64{"input": 1000, "output": 0, "cache_read": 0, "reasoning": 0},
		})
		if got.Status != "known" || got.PriceSource != tc.source || got.CatalogID != tc.catalog {
			t.Errorf("%s price %+v", tc.reported, got)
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
}

func TestComposerAndDefaultStayUnpricedUnlessCatalogHasThem(t *testing.T) {
	cat := Bundled()
	for _, id := range []string{"default", "composer-2.5"} {
		m, reason := cat.Resolve(id)
		if m.Model != nil || !strings.Contains(reason, id) {
			t.Fatalf("%s: %+v %q", id, m, reason)
		}
	}
	if !strings.Contains(unpricedGrokIDs["composer-2.5"], "cursor.com/changelog/composer-2-5") {
		t.Fatal("composer reason should cite the source of the two published tiers")
	}

	override := mustFixture(t, &Model{
		ID:     "composer-2.5",
		Prices: map[string]string{"prompt": "0.000003", "completion": "0.000015"},
	})
	m, reason := override.Resolve("composer-2.5")
	if reason != "" || m.Model == nil || m.By != "exact" {
		t.Fatalf("user catalog should win: %+v %q", m, reason)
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

func modelID(m Match) string {
	if m.Model == nil {
		return ""
	}
	return m.Model.ID
}
