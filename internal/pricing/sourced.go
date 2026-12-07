package pricing

// sourcedModels are official vendor prices for models missing from the
// bundled OpenRouter snapshot (retrieved 2026-11-10). They are merged only
// when the catalog does not already have the id, so a later `sdf prices
// refresh` and every existing row stay unchanged.
//
// Prices are USD per token (the OpenRouter catalog unit). Fetched 2026-12-07.
var sourcedModels = []*Model{
	// https://developers.openai.com/api/docs/models/gpt-6.2-sol
	// Standard short-context: $2 / $0.10 cached / $2.50 30m write / $10 per 1M.
	// Requests with more than 272K input tokens: input and cache rates
	// double, output is 1.5×, for the full request. 12-hour cache writes
	// ($5/1M short context) are omitted so an undifferentiated cache-write
	// count can still use the 30-minute rate, matching other GPT rows in
	// the bundled snapshot.
	gpt62sol(),
	// https://developers.openai.com/api/docs/models/gpt-6.2-astra
	// Standard short-context: $8 / $0.40 cached / $10 30m write / $40 per 1M.
	// Same 272K long-context rule as gpt-6.2-sol.
	gpt62astra(),
	// https://aistudio.google.com/docs/choosing-a-model
	// https://aistudio.google.com/docs/models/gemini-4-neon
	// Paid tier $3 / $15 per 1M; implicit cache $0.15 per 1M (explicit
	// cache is not supported on the AI Studio page, so no write rate).
	gemini4("google/gemini-4-neon", "0.000003", "0.000015", "0.00000015", "https://aistudio.google.com/docs/models/gemini-4-neon"),
	// https://aistudio.google.com/docs/models/gemini-4-carbon
	// Paid tier $4 / $20 per 1M; implicit cache $0.20 per 1M.
	gemini4("google/gemini-4-carbon", "0.000004", "0.00002", "0.0000002", "https://aistudio.google.com/docs/models/gemini-4-carbon"),
	// https://aistudio.google.com/docs/models/gemini-4-hydrogen
	// https://aistudio.google.com/docs/choosing-a-model
	// Paid tier $1.50 / $7.50 per 1M; implicit cache $0.075 per 1M
	// (listed on the Hydrogen model page; also 95% of the input rate).
	gemini4("google/gemini-4-hydrogen", "0.0000015", "0.0000075", "0.000000075", "https://aistudio.google.com/docs/models/gemini-4-hydrogen"),
	// https://platform.claude.com/docs/en/about-claude/pricing
	// Retired from the Claude API (except Google Cloud managed); last listed
	// rates $3 / $3.75 5m write / $6 1h write / $0.30 cache read / $15 per 1M.
	// The bundled snapshot has no anthropic/claude-sonnet-4 row.
	claudeSonnet4(),
	// Official GLM-5.3 rates for the Grok TUI id glm-5p3. That spelling is
	// not the catalog id z-ai/glm-5.3, so this row is still merged when
	// the id is absent. z-ai/glm-5.2 and z-ai/glm-5.3 carry the same
	// official rates through officialOverrides on the bundled table and
	// on a refresh cache. glm-5.3 is not a cheaper OpenRouter endpoint.
	// mergeSourced still does not replace an existing id.
	// https://docs.z.ai/guides/overview/pricing
	// https://fireworks.ai/models/fireworks/glm-5p3
	// $1.40 input / $0.26 cached input / $4.40 output per 1M. Cached-input
	// storage is listed as limited-time free, so there is no write rate.
	glm5p3(),
}

// officialOverride is the vendor price copied onto one catalog id.
// Prices are USD per token.
type officialOverride struct {
	source     string
	priceDate  string
	prompt     string
	completion string
	cacheRead  string
}

// officialOverrides are the vendor's single published price for catalog ids
// whose OpenRouter rate is not that price. applyCatalogPolicy copies these
// onto table "bundled" and "cache" only. An existing row is replaced with
// only the official prompt, completion, and input_cache_read keys.
// HasOverrides is cleared and Overrides is nil, so a refresh cache cannot
// keep a cheaper min_prompt_tokens tier or an extra price key. A row missing
// from a cache snapshot is inserted the same way, so a refresh that dropped
// the id still prices at the official rate. A --prices file (table "file")
// is not repriced or relabeled. Fetch writes the OpenRouter snapshot unchanged.
//
// https://docs.z.ai/guides/overview/pricing checked 2026-12-07.
// GLM-5.2 and GLM-5.3: $1.40 input / $0.26 cached input / $4.40 output per 1M.
var officialOverrides = map[string]officialOverride{
	"z-ai/glm-5.2": {source: zaiPricingURL, priceDate: sourcedAt, prompt: glmPrompt, completion: glmCompletion, cacheRead: glmCacheRead},
	"z-ai/glm-5.3": {source: zaiPricingURL, priceDate: sourcedAt, prompt: glmPrompt, completion: glmCompletion, cacheRead: glmCacheRead},
}

// glmLatestID has no first-party page. On bundled and cache catalogs the
// OpenRouter rate is kept and labelled as a cheapest-endpoint fallback.
const (
	glmLatestID           = "~z-ai/glm-latest"
	glmLatestFallbackNote = "OpenRouter cheapest-endpoint fallback, not an official vendor rate"
)

// applyCatalogPolicy enforces the #435 rules on the bundled table and on a
// refresh cache after Parse. It does not run for a --prices file, and it
// does not change the JSON Fetch wrote.
func applyCatalogPolicy(cat *Catalog) {
	if cat == nil || (cat.Table != "bundled" && cat.Table != "cache") {
		return
	}
	if cat.Models == nil {
		cat.Models = map[string]*Model{}
	}
	if cat.suffix == nil {
		cat.suffix = map[string][]string{}
	}
	for id, ov := range officialOverrides {
		model := cat.Models[id]
		if model == nil {
			if cat.Table != "cache" {
				continue
			}
			model = &Model{ID: id}
			applyOfficialOverride(model, ov)
			cat.Models[id] = model
			indexSuffix(cat, id)
			continue
		}
		applyOfficialOverride(model, ov)
	}
	for id := range unpricedOpenRouterIDs {
		if cat.Models[id] == nil {
			continue
		}
		delete(cat.Models, id)
		unindexSuffix(cat, id)
	}
	if model := cat.Models[glmLatestID]; model != nil {
		model.Note = glmLatestFallbackNote
	}
}

// applyOfficialOverride writes the three official rates onto model and
// clears override tiers and any extra price key. Insert and replace both
// call it, so neither path can keep a key the other drops. The insert path
// indexes the suffix itself.
func applyOfficialOverride(model *Model, ov officialOverride) {
	model.Prices = map[string]string{
		"prompt":           ov.prompt,
		"completion":       ov.completion,
		"input_cache_read": ov.cacheRead,
	}
	model.HasOverrides = false
	model.Overrides = nil
	model.Source = ov.source
	model.PriceDate = ov.priceDate
}

const (
	sourcedAt     = "2026-12-07T00:00:00Z"
	zaiPricingURL = "https://docs.z.ai/guides/overview/pricing"
	glmPrompt     = "0.0000014"
	glmCompletion = "0.0000044"
	glmCacheRead  = "0.00000026"
)

func gpt62sol() *Model {
	long := int64(272000)
	return &Model{
		ID:        "openai/gpt-6.2-sol",
		Source:    "https://developers.openai.com/api/docs/models/gpt-6.2-sol",
		PriceDate: sourcedAt,
		Prices: map[string]string{
			"prompt":            "0.000002",
			"completion":        "0.00001",
			"input_cache_read":  "0.0000001",
			"input_cache_write": "0.0000025",
		},
		HasOverrides: true,
		Overrides: []Override{{
			MinPromptTokens: &long,
			Prices: map[string]string{
				"prompt":            "0.000004",
				"completion":        "0.000015",
				"input_cache_read":  "0.0000002",
				"input_cache_write": "0.000005",
			},
		}},
	}
}

func gpt62astra() *Model {
	long := int64(272000)
	return &Model{
		ID:        "openai/gpt-6.2-astra",
		Source:    "https://developers.openai.com/api/docs/models/gpt-6.2-astra",
		PriceDate: sourcedAt,
		Prices: map[string]string{
			"prompt":            "0.000008",
			"completion":        "0.00004",
			"input_cache_read":  "0.0000004",
			"input_cache_write": "0.00001",
		},
		HasOverrides: true,
		Overrides: []Override{{
			MinPromptTokens: &long,
			Prices: map[string]string{
				"prompt":            "0.000016",
				"completion":        "0.00006",
				"input_cache_read":  "0.0000008",
				"input_cache_write": "0.00002",
			},
		}},
	}
}

func gemini4(id, prompt, completion, cacheRead, source string) *Model {
	return &Model{
		ID:        id,
		Source:    source,
		PriceDate: sourcedAt,
		Prices: map[string]string{
			"prompt":           prompt,
			"completion":       completion,
			"input_cache_read": cacheRead,
		},
	}
}

func claudeSonnet4() *Model {
	// The retired model's pricing page no longer lists a >200K
	// long-context tier (unlike the bundled claude-sonnet-4.5 row), so
	// these are the standard rates only.
	return &Model{
		ID:        "anthropic/claude-sonnet-4",
		Source:    "https://platform.claude.com/docs/en/about-claude/pricing",
		PriceDate: sourcedAt,
		Prices: map[string]string{
			"prompt":               "0.000003",
			"completion":           "0.000015",
			"input_cache_read":     "0.0000003",
			"input_cache_write":    "0.00000375",
			"input_cache_write_1h": "0.000006",
		},
	}
}

func glm5p3() *Model {
	return &Model{
		ID:        "z-ai/glm-5p3",
		Source:    zaiPricingURL,
		PriceDate: sourcedAt,
		Prices: map[string]string{
			"prompt":           glmPrompt,
			"completion":       glmCompletion,
			"input_cache_read": glmCacheRead,
		},
	}
}

func mergeSourced(cat *Catalog) {
	if cat == nil {
		return
	}
	for _, model := range sourcedModels {
		if model == nil || model.ID == "" {
			continue
		}
		if _, exists := cat.Models[model.ID]; exists {
			continue
		}
		cat.Models[model.ID] = model
		indexSuffix(cat, model.ID)
	}
}
