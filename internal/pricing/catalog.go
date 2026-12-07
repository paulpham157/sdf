// Package pricing prices a session from token counts and a catalog copied
// from OpenRouter's public models API.
//
// The bundled file is internal/pricing/openrouter.json. Each pricing string
// is the value OpenRouter published for that model at retrieved_at, except
// rows replaced with one official vendor rate (officialOverrides in
// sourced.go) and rows removed because the vendor publishes more than one
// rate (unpriced.go). The same policy is applied when a refresh cache is
// loaded. A missing official GLM row is inserted then. SDF does not fill in
// any other missing price.
// https://openrouter.ai/api/v1/models and
// https://openrouter.ai/docs/guides/overview/models (USD per token; "0"
// means that component is free; pricing.overrides are conditional rates).
// Overrides that only use min_prompt_tokens are applied when the prompt
// token count can be compared to the threshold; any other condition key
// leaves the cost unknown.
//
// Grok Build TUI ids (`grok models`) that miss that first pass are rewritten
// in grok_alias.go (dash-to-dot versions and a small same-model alias
// table). Official vendor prices for models absent from the bundled
// snapshot are merged in sourced.go and never replace an existing row.
// Bundled and a refresh cache apply catalog policy: official GLM-5.2 and
// GLM-5.3 rates, DeepSeek peak/off-peak ids dropped, and ~z-ai/glm-latest
// noted as an OpenRouter cheapest-endpoint fallback. A --prices file is
// not repriced, relabeled, or stripped. Ids in unpricedOpenRouterIDs are
// unknown before a suffix or alias match. A --prices file that contains
// the exact id still prices it; a refresh cache does not. Another row that
// only shares the suffix cannot price it. The bundled z-ai/glm-5.2 and
// z-ai/glm-5.3 rows are the official Z.AI rates, the same schedule as the
// sourced id z-ai/glm-5p3, not a cheaper OpenRouter endpoint.
package pricing

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SourceURL is the OpenRouter models list the catalog is copied from.
const SourceURL = "https://openrouter.ai/api/v1/models"

//go:embed openrouter.json
var bundledJSON []byte

// Catalog is one snapshot of per-token prices.
type Catalog struct {
	Source         string
	RetrievedAt    time.Time
	RetrievedAtRaw string
	Table          string // bundled, cache, or file
	Warning        string
	Models         map[string]*Model
	suffix         map[string][]string
}

// Model is one catalog row. Prices holds the string fields from the API.
// HasOverrides is true when the row included a non-empty pricing.overrides
// array. Those entries are stored in Overrides and applied when the
// condition is min_prompt_tokens and the prompt token count is known.
type Model struct {
	ID           string
	Prices       map[string]string
	HasOverrides bool
	Overrides    []Override
	// Source and PriceDate are set on rows added from official vendor
	// pages (sourced.go). Empty means the catalog-level OpenRouter source
	// and retrieved_at apply.
	Source    string
	PriceDate string
	// Note is copied onto a known Cost. Catalog policy sets it on
	// ~z-ai/glm-latest for the bundled table and a refresh cache. It stays
	// empty for every other row and for a --prices file.
	Note string
}

// Override is one pricing.overrides entry from the OpenRouter row.
// MinPromptTokens is the only condition this package applies. Any other
// condition key is listed in UnknownConditions and leaves the cost unknown.
type Override struct {
	MinPromptTokens   *int64
	Prices            map[string]string
	UnknownConditions []string
}

type fileModel struct {
	ID      string          `json:"id"`
	Pricing json.RawMessage `json:"pricing"`
}

type fileDoc struct {
	Source      string      `json:"source"`
	RetrievedAt string      `json:"retrieved_at"`
	Models      []fileModel `json:"models"`
	ModelCount  int         `json:"model_count"`
	Skipped     int         `json:"skipped"`
}

var (
	bundledOnce sync.Once
	bundled     *Catalog
	bundledErr  error
)

// Bundled returns the catalog compiled into the binary.
func Bundled() *Catalog {
	bundledOnce.Do(func() {
		bundled, bundledErr = Parse(bundledJSON, "bundled")
		if bundledErr == nil {
			applyCatalogPolicy(bundled)
			mergeSourced(bundled)
		}
	})
	if bundledErr != nil {
		panic(bundledErr)
	}
	return bundled
}

// Parse decodes a catalog file. table is "bundled", "cache", or "file".
func Parse(data []byte, table string) (*Catalog, error) {
	var doc fileDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("price catalog: %w", err)
	}
	return build(doc, table)
}

func build(doc fileDoc, table string) (*Catalog, error) {
	if doc.Source == "" {
		return nil, fmt.Errorf("price catalog: missing source")
	}
	if doc.Source != SourceURL && doc.Source != testSource {
		return nil, fmt.Errorf("price catalog: source %q is not %s", doc.Source, SourceURL)
	}
	when, err := time.Parse(time.RFC3339, doc.RetrievedAt)
	if err != nil {
		return nil, fmt.Errorf("price catalog: retrieved_at: %w", err)
	}
	cat := &Catalog{
		Source:         doc.Source,
		RetrievedAt:    when.UTC(),
		RetrievedAtRaw: doc.RetrievedAt,
		Table:          table,
		Models:         make(map[string]*Model, len(doc.Models)),
		suffix:         map[string][]string{},
	}
	for _, row := range doc.Models {
		model, err := decodeModel(row)
		if err != nil {
			return nil, err
		}
		if _, ok := cat.Models[model.ID]; ok {
			return nil, fmt.Errorf("price catalog: duplicate model %q", model.ID)
		}
		cat.Models[model.ID] = model
		// The suffix keeps a trailing ":batch" or ":free". A bare id such
		// as "deepseek-v4.1-flash-1017" does not select the :batch row.
		indexSuffix(cat, model.ID)
	}
	if doc.ModelCount != 0 && doc.ModelCount != len(cat.Models) {
		return nil, fmt.Errorf("price catalog: model_count is %d, parsed %d", doc.ModelCount, len(cat.Models))
	}
	return cat, nil
}

// indexSuffix records id under the vendor suffix when the id has exactly
// one slash. The suffix keeps a trailing ":batch" or ":free".
func indexSuffix(cat *Catalog, id string) {
	if slash := strings.IndexByte(id, '/'); slash > 0 && strings.IndexByte(id[slash+1:], '/') < 0 {
		suffix := id[slash+1:]
		cat.suffix[suffix] = append(cat.suffix[suffix], id)
	}
}

// unindexSuffix removes id from that suffix list. An empty list is deleted
// so a bare id does not resolve to a row the catalog no longer has.
func unindexSuffix(cat *Catalog, id string) {
	slash := strings.IndexByte(id, '/')
	if slash <= 0 || strings.IndexByte(id[slash+1:], '/') >= 0 || cat.suffix == nil {
		return
	}
	suffix := id[slash+1:]
	hits := cat.suffix[suffix]
	kept := make([]string, 0, len(hits))
	for _, existing := range hits {
		if existing != id {
			kept = append(kept, existing)
		}
	}
	if len(kept) == 0 {
		delete(cat.suffix, suffix)
		return
	}
	cat.suffix[suffix] = kept
}

func decodeModel(row fileModel) (*Model, error) {
	if row.ID == "" {
		return nil, fmt.Errorf("price catalog: model with empty id")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(row.Pricing, &raw); err != nil {
		return nil, fmt.Errorf("price catalog: %s: %w", row.ID, err)
	}
	prices := make(map[string]string, len(raw))
	var overrides []Override
	hasOverrides := false
	for key, value := range raw {
		if key == "overrides" {
			items, err := decodeOverrides(row.ID, value)
			if err != nil {
				return nil, err
			}
			overrides = items
			hasOverrides = len(items) > 0
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return nil, fmt.Errorf("price catalog: %s %s is not a string", row.ID, key)
		}
		prices[key] = text
	}
	if _, ok := prices["prompt"]; !ok {
		return nil, fmt.Errorf("price catalog: %s has no prompt price", row.ID)
	}
	if _, ok := prices["completion"]; !ok {
		return nil, fmt.Errorf("price catalog: %s has no completion price", row.ID)
	}
	return &Model{ID: row.ID, Prices: prices, HasOverrides: hasOverrides, Overrides: overrides}, nil
}

func decodeOverrides(modelID string, raw json.RawMessage) ([]Override, error) {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("price catalog: %s overrides: %w", modelID, err)
	}
	out := make([]Override, 0, len(items))
	for _, item := range items {
		ov := Override{Prices: map[string]string{}}
		var unknown []string
		for key, value := range item {
			switch {
			case key == "min_prompt_tokens":
				n, err := parseNonNegInt(value)
				if err != nil {
					unknown = append(unknown, "min_prompt_tokens")
					continue
				}
				ov.MinPromptTokens = &n
			case overridePriceField[key]:
				var text string
				if err := json.Unmarshal(value, &text); err != nil {
					return nil, fmt.Errorf("price catalog: %s overrides %s is not a string", modelID, key)
				}
				ov.Prices[key] = text
			default:
				unknown = append(unknown, key)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			ov.UnknownConditions = unknown
		}
		out = append(out, ov)
	}
	return out, nil
}

// Match is one reported model id resolved to a catalog row.
type Match struct {
	Model    *Model
	By       string // exact, openrouter_prefix, unique_suffix, or grok_alias
	Reported string
}

// Resolve maps one reported model id onto a catalog row.
// An ambiguous or missing id returns a reason and a nil model.
// resolveDirect tries an exact id, then an openrouter/ prefix, then
// unpricedOpenRouterIDs (the reported id, that id with an openrouter/
// prefix removed, or a bare id equal to the part after the vendor slash),
// then a unique suffix. The unpriced check is before the suffix. Alias
// paths call resolveDirect, so neither a suffix nor an alias can price an
// unpriced id. A --prices file that contains the catalog id still prices
// the exact id and the openrouter/ prefix form: those matches run first
// and a file catalog skips catalog policy. A refresh cache drops these
// ids in applyCatalogPolicy. The suffix key keeps ":batch", so a bare id
// does not select a priced batch row. Grok Build TUI ids that are not
// unpriced are then tried as aliases (dash-to-dot versions and grokAliases)
// and recorded as matched by grok_alias.
func (c *Catalog) Resolve(reported string) (Match, string) {
	reported = strings.TrimSpace(reported)
	if reported == "" {
		return Match{}, "empty model id"
	}
	if m, reason, found := c.resolveDirect(reported); found {
		return m, reason
	}
	if reason, ok := unpricedGrokIDs[reported]; ok {
		return Match{}, reason
	}
	if target, ok := grokAliases[reported]; ok {
		if m, reason, found := c.resolveDirect(target); found {
			return aliasMatch(reported, m, reason)
		}
	}
	if norm := dashVersionToDot(reported); norm != reported {
		if m, reason, found := c.resolveDirect(norm); found {
			return aliasMatch(reported, m, reason)
		}
	}
	return Match{}, fmt.Sprintf("no price for model %q in the OpenRouter catalog retrieved %s", reported, c.RetrievedAtRaw)
}

// CachePath is the optional snapshot written by `sdf prices refresh`.
// SDF_PRICE_CACHE overrides the directory. An empty SDF_PRICE_CACHE uses
// the user cache directory.
func CachePath() (string, error) {
	dir := os.Getenv("SDF_PRICE_CACHE")
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "sdf")
	}
	return filepath.Join(dir, "openrouter-models.json"), nil
}

// NewFixture builds a catalog for tests. source is test-fixture, not OpenRouter.
func NewFixture(retrievedAt string, models []*Model) (*Catalog, error) {
	when, err := time.Parse(time.RFC3339, retrievedAt)
	if err != nil {
		return nil, err
	}
	cat := &Catalog{
		Source:         testSource,
		RetrievedAt:    when.UTC(),
		RetrievedAtRaw: retrievedAt,
		Table:          "file",
		Models:         make(map[string]*Model, len(models)),
		suffix:         map[string][]string{},
	}
	for _, model := range models {
		if model == nil || model.ID == "" {
			return nil, fmt.Errorf("fixture model is missing an id")
		}
		if _, ok := model.Prices["prompt"]; !ok {
			return nil, fmt.Errorf("fixture %s has no prompt price", model.ID)
		}
		if _, ok := model.Prices["completion"]; !ok {
			return nil, fmt.Errorf("fixture %s has no completion price", model.ID)
		}
		if _, ok := cat.Models[model.ID]; ok {
			return nil, fmt.Errorf("fixture duplicate model %q", model.ID)
		}
		cat.Models[model.ID] = model
		indexSuffix(cat, model.ID)
	}
	return cat, nil
}

// ResolveCatalog picks the table for a summary.
// spec "" uses the cache file when it exists and otherwise the bundled table.
// spec "bundled" forces the embedded table. Any other spec is a file path.
func ResolveCatalog(spec string) (*Catalog, error) {
	switch spec {
	case "bundled":
		return Bundled(), nil
	case "":
		path, err := CachePath()
		if err != nil {
			cat := Bundled()
			clone := *cat
			clone.Warning = "price cache path: " + err.Error()
			return &clone, nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return Bundled(), nil
			}
			return nil, fmt.Errorf("price cache: %w", err)
		}
		cat, err := Parse(data, "cache")
		if err != nil {
			return nil, fmt.Errorf("price cache %s: %w", path, err)
		}
		applyCatalogPolicy(cat)
		mergeSourced(cat)
		return cat, nil
	default:
		data, err := os.ReadFile(spec)
		if err != nil {
			return nil, fmt.Errorf("price catalog: %w", err)
		}
		return Parse(data, "file")
	}
}

// overridePriceField is the set of rate keys that may appear on a
// pricing.overrides entry. Condition keys are handled separately.
var overridePriceField = map[string]bool{
	"prompt":               true,
	"completion":           true,
	"request":              true,
	"image":                true,
	"image_output":         true,
	"image_token":          true,
	"web_search":           true,
	"internal_reasoning":   true,
	"input_cache_read":     true,
	"input_cache_write":    true,
	"input_cache_write_1h": true,
	"audio":                true,
	"audio_output":         true,
	"input_audio_cache":    true,
}

func parseNonNegInt(raw json.RawMessage) (int64, error) {
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil && n >= 0 {
		return n, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		n, err = strconv.ParseInt(text, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("not a non-negative integer: %s", text)
		}
		return n, nil
	}
	return 0, fmt.Errorf("not a non-negative integer")
}
