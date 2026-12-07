package pricing

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/genai"
)

// Usage is the token total a summary already reduced.
// Source is the summary's tokens_source string. The counts must already
// follow that agent's de-dup rule (Codex response.completed takes a max for
// the prefix; OpenCode sums per-request counts; Pi sums per-turn input and
// output and drops cache and reasoning).
type Usage struct {
	Models []string
	Tokens map[string]float64
	Source string
	// Requests are per-request token maps when those counts still exist
	// (for example each grok_code.api_request log). Keys match the
	// pricing rule for Source. Each request is priced with its own
	// override tier and the USD totals are added.
	Requests []map[string]float64
	// RequestSkipReason is set when per-request counts were present but
	// were not used (for example they did not match the metric totals).
	RequestSkipReason string
}

// Cost is the computed price for one session.
// USD is omitted when Status is "unknown", so a missing price is not zero.
type Cost struct {
	Status      string      `json:"status"`
	USD         string      `json:"usd,omitempty"`
	Reason      string      `json:"reason,omitempty"`
	Model       string      `json:"model,omitempty"`
	CatalogID   string      `json:"catalog_id,omitempty"`
	MatchedBy   string      `json:"matched_by,omitempty"`
	PriceSource string      `json:"price_source,omitempty"`
	PriceDate   string      `json:"price_date,omitempty"`
	PriceTable  string      `json:"price_table,omitempty"`
	Method      string      `json:"method,omitempty"`
	Note        string      `json:"note,omitempty"`
	Components  []Component `json:"components,omitempty"`
}

// Component is one priced bucket after the agent's overlap rule.
type Component struct {
	Name        string `json:"name"`
	Tokens      string `json:"tokens"`
	USDPerToken string `json:"usd_per_token"`
	USD         string `json:"usd"`
}

type bucket struct {
	name   string
	tokens *big.Rat
	// priceKey is the OpenRouter field for this bucket.
	priceKey string
	// fallbackKey is used when priceKey is absent. Reasoning tokens are part
	// of output, so a missing internal_reasoning rate uses completion.
	fallbackKey string
	// conflictKey is a second published rate for the same undifferentiated
	// count (cache write, 5-minute versus 1-hour). If both exist and differ,
	// the cost is unknown.
	conflictKey string
}

// Price multiplies usage by the catalog. It never returns a zero cost for
// an unknown model or a missing component price.
func Price(cat *Catalog, usage Usage) Cost {
	if cat == nil {
		return Cost{Status: "unknown", Reason: "no price catalog"}
	}
	out := Cost{
		PriceSource: cat.Source,
		PriceDate:   cat.RetrievedAtRaw,
		PriceTable:  cat.Table,
	}
	if cat.Warning != "" {
		out.Note = cat.Warning
	}
	if len(usage.Tokens) == 0 {
		out.Status = "unknown"
		out.Reason = "no token counts"
		return out
	}
	for key, value := range usage.Tokens {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			out.Status = "unknown"
			out.Reason = fmt.Sprintf("token count %s is not a non-negative number", key)
			return out
		}
	}
	models := uniqueModels(usage.Models)
	if len(models) == 0 {
		out.Status = "unknown"
		out.Reason = "no model id on the session"
		return out
	}
	var (
		match Match
		by    string
	)
	for _, reported := range models {
		one, reason := cat.Resolve(reported)
		if reason != "" {
			out.Status = "unknown"
			out.Reason = reason
			out.Model = reported
			return out
		}
		if match.Model == nil {
			match = one
			by = one.By
			continue
		}
		if match.Model.ID != one.Model.ID {
			out.Status = "unknown"
			out.Reason = "session models price as different catalog ids: " + match.Model.ID + ", " + one.Model.ID
			out.Model = strings.Join(models, ", ")
			return out
		}
		if by != one.By {
			by = "mixed"
		}
	}
	out.Model = strings.Join(models, ", ")
	out.CatalogID = match.Model.ID
	out.MatchedBy = by
	if match.Model.Source != "" {
		out.PriceSource = match.Model.Source
		if match.Model.PriceDate != "" {
			out.PriceDate = match.Model.PriceDate
		}
	}
	if len(usage.Requests) > 0 {
		return priceRequests(out, match.Model, usage)
	}
	out = priceTokens(out, match.Model, usage.Source, usage.Tokens, false)
	if out.Status == "unknown" && usage.RequestSkipReason != "" {
		if out.Reason != "" {
			out.Reason = out.Reason + "; " + usage.RequestSkipReason
		} else {
			out.Reason = usage.RequestSkipReason
		}
	}
	return out
}

func priceRequests(out Cost, model *Model, usage Usage) Cost {
	warning := out.Note
	var total big.Rat
	var notes []string
	var method string
	type merge struct {
		tokens *big.Rat
		usd    *big.Rat
		rate   string
		mixed  bool
	}
	byName := map[string]*merge{}
	var names []string
	priced := 0
	for i, req := range usage.Requests {
		if len(req) == 0 {
			continue
		}
		part := priceTokens(out, model, usage.Source, req, true)
		if part.Status != "known" {
			if len(usage.Requests) > 1 && part.Reason != "" {
				part.Reason = fmt.Sprintf("request %d: %s", i+1, part.Reason)
			}
			return part
		}
		amount, ok := new(big.Rat).SetString(part.USD)
		if !ok {
			part.Status = "unknown"
			part.USD = ""
			part.Components = nil
			part.Reason = "computed amount is not a terminating decimal"
			return part
		}
		total.Add(&total, amount)
		priced++
		if method == "" {
			method = part.Method
		}
		if part.Note != "" {
			notes = append(notes, part.Note)
		}
		for _, item := range part.Components {
			cur, ok := byName[item.Name]
			if !ok {
				tokens, tokOK := new(big.Rat).SetString(item.Tokens)
				usd, usdOK := new(big.Rat).SetString(item.USD)
				if !tokOK || !usdOK {
					out.Status = "unknown"
					out.Reason = "computed amount is not a terminating decimal"
					out.Components = nil
					return out
				}
				byName[item.Name] = &merge{tokens: tokens, usd: usd, rate: item.USDPerToken}
				names = append(names, item.Name)
				continue
			}
			tokens, tokOK := new(big.Rat).SetString(item.Tokens)
			usd, usdOK := new(big.Rat).SetString(item.USD)
			if !tokOK || !usdOK {
				out.Status = "unknown"
				out.Reason = "computed amount is not a terminating decimal"
				out.Components = nil
				return out
			}
			cur.tokens.Add(cur.tokens, tokens)
			cur.usd.Add(cur.usd, usd)
			if item.USDPerToken != cur.rate {
				cur.mixed = true
			}
		}
	}
	if priced == 0 {
		return priceTokens(out, model, usage.Source, usage.Tokens, false)
	}
	text, ok := decimalString(&total)
	if !ok {
		out.Status = "unknown"
		out.Reason = "computed amount is not a terminating decimal"
		out.Components = nil
		return out
	}
	out.Status = "known"
	out.USD = text
	if priced > 1 {
		out.Method = fmt.Sprintf("sum of %d per-request costs; %s", priced, method)
	} else {
		out.Method = method
	}
	for _, name := range names {
		cur := byName[name]
		tokenText, tokOK := decimalString(cur.tokens)
		usdText, usdOK := decimalString(cur.usd)
		if !tokOK || !usdOK {
			out.Status = "unknown"
			out.Reason = "computed amount is not a terminating decimal"
			out.Components = nil
			return out
		}
		rate := cur.rate
		if cur.mixed {
			rate = "mixed"
			notes = append(notes, name+" tokens used more than one rate")
		}
		out.Components = append(out.Components, Component{
			Name:        name,
			Tokens:      tokenText,
			USDPerToken: rate,
			USD:         usdText,
		})
	}
	notes = append(notes, feeNote(model))
	out.Note = joinNotes(warning, uniqueNotes(notes))
	return out
}

func priceTokens(out Cost, model *Model, source string, tokens map[string]float64, singleRequest bool) Cost {
	out.Components = nil
	buckets, method, reason := bucketsFor(source, tokens)
	if reason != "" {
		out.Status = "unknown"
		out.Reason = reason
		out.USD = ""
		out.Method = ""
		return out
	}
	out.Method = method
	prices, rateNote, reason := pricesFor(model, source, tokens, singleRequest)
	if reason != "" {
		out.Status = "unknown"
		out.Reason = reason
		out.USD = ""
		out.Components = nil
		return out
	}
	var total big.Rat
	var notes []string
	if rateNote != "" {
		notes = append(notes, rateNote)
	}
	for _, item := range buckets {
		if item.tokens.Sign() == 0 {
			continue
		}
		perToken, priceText, note, reason := rateFor(model, item, prices)
		if reason != "" {
			out.Status = "unknown"
			out.Reason = reason
			out.Method = method
			out.USD = ""
			out.Components = nil
			return out
		}
		if note != "" {
			notes = append(notes, note)
		}
		usd := new(big.Rat).Mul(item.tokens, perToken)
		total.Add(&total, usd)
		tokenText, ok := decimalString(item.tokens)
		usdText, usdOK := decimalString(usd)
		if !ok || !usdOK {
			out.Status = "unknown"
			out.Reason = "computed amount is not a terminating decimal"
			out.USD = ""
			out.Components = nil
			return out
		}
		out.Components = append(out.Components, Component{
			Name:        item.name,
			Tokens:      tokenText,
			USDPerToken: priceText,
			USD:         usdText,
		})
	}
	text, ok := decimalString(&total)
	if !ok {
		out.Status = "unknown"
		out.Reason = "computed amount is not a terminating decimal"
		out.USD = ""
		out.Components = nil
		return out
	}
	out.Status = "known"
	out.USD = text
	out.Reason = ""
	if !singleRequest {
		notes = append(notes, feeNote(model))
		out.Note = joinNotes(out.Note, uniqueNotes(notes))
	} else {
		out.Note = joinNotes("", uniqueNotes(notes))
	}
	return out
}

func rateFor(model *Model, item bucket, prices map[string]string) (rate *big.Rat, priceText, note, reason string) {
	if prices == nil {
		prices = model.Prices
	}
	key := item.priceKey
	if item.conflictKey != "" {
		primary, primaryOK := prices[item.priceKey]
		alt, altOK := prices[item.conflictKey]
		switch {
		case primaryOK && altOK && primary != alt:
			return nil, "", "", "model " + model.ID + " publishes both " + item.priceKey + " and " + item.conflictKey + " at different rates, and the token count does not say which rate applied"
		case primaryOK:
			key = item.priceKey
		case altOK:
			return nil, "", "", "model " + model.ID + " has " + item.conflictKey + " but no " + item.priceKey + ", and the token count does not say which cache lifetime was written"
		default:
			return nil, "", "", "catalog has no " + item.priceKey + " price for model " + model.ID
		}
	}
	text, ok := prices[key]
	if !ok || text == "" {
		if item.fallbackKey != "" {
			text, ok = prices[item.fallbackKey]
			key = item.fallbackKey
			note = item.name + " tokens are priced at " + item.fallbackKey + " because the catalog has no " + item.priceKey + " price"
		}
	}
	if (!ok || text == "") && item.priceKey == "input_cache_read" && freeAtZero(model.ID, prices) {
		return new(big.Rat), "0", item.name + " tokens are priced at 0 because " + model.ID + " is an OpenRouter :free variant with prompt and completion 0 and no input_cache_read price", ""
	}
	if !ok || text == "" {
		return nil, "", "", "catalog has no " + item.priceKey + " price for model " + model.ID
	}
	parsed, err := parseDecimal(text)
	if err != nil {
		return nil, "", "", "catalog price " + key + " for model " + model.ID + " is not a decimal"
	}
	if parsed.Sign() < 0 {
		return nil, "", "", "catalog price " + key + " for model " + model.ID + " is negative"
	}
	return parsed, text, note, ""
}

// freeAtZero reports whether id is an OpenRouter :free variant whose prompt
// and completion prices are both zero. OpenRouter sets prompt and completion
// to 0 on :free models and serves them without cost (Models API reference,
// "Sentinel prices"; Free Variant guide), so a cached input token there is
// input on a $0 model. It is not used for paid rows, where a cache-read rate
// depends on the provider that served the request (issue #243).
func freeAtZero(id string, prices map[string]string) bool {
	if !strings.HasSuffix(id, ":free") {
		return false
	}
	for _, key := range []string{"prompt", "completion"} {
		text, ok := prices[key]
		if !ok || text == "" {
			return false
		}
		rate, err := parseDecimal(text)
		if err != nil || rate.Sign() != 0 {
			return false
		}
	}
	return true
}

func feeNote(model *Model) string {
	var names []string
	for _, key := range []string{"request", "image", "image_output", "image_token", "web_search", "audio", "audio_output", "input_audio_cache"} {
		text, ok := model.Prices[key]
		if !ok || text == "" || text == "0" {
			continue
		}
		rate, err := parseDecimal(text)
		if err != nil || rate.Sign() == 0 {
			continue
		}
		names = append(names, key)
	}
	if len(names) == 0 {
		return ""
	}
	return "token prices only; catalog also lists " + strings.Join(names, ", ") + ", which were not added because those units are not in the token totals"
}

func bucketsFor(source string, tokens map[string]float64) ([]bucket, string, string) {
	switch source {
	case "metrics claude_code.token.usage":
		return disjoint(tokens, map[string]bucketSpec{
			"input":         {name: "input", priceKey: "prompt"},
			"output":        {name: "output", priceKey: "completion"},
			"cacheRead":     {name: "cache_read", priceKey: "input_cache_read"},
			"cacheCreation": {name: "cache_write", priceKey: "input_cache_write", conflictKey: "input_cache_write_1h"},
		}, "Claude Code token types are disjoint: input excludes cache read and cache creation (monitoring-usage)")
	case "logs claude_code.api_request":
		return disjoint(tokens, map[string]bucketSpec{
			"input_tokens":          {name: "input", priceKey: "prompt"},
			"output_tokens":         {name: "output", priceKey: "completion"},
			"cache_read_tokens":     {name: "cache_read", priceKey: "input_cache_read"},
			"cache_creation_tokens": {name: "cache_write", priceKey: "input_cache_write", conflictKey: "input_cache_write_1h"},
		}, "Claude Code api_request token fields are disjoint: input_tokens excludes cache read and cache creation")
	case "metrics codex.turn.token_usage":
		return codexBuckets(tokens, map[string]string{
			"input":             "input",
			"cached_input":      "cache_read",
			"cache_write_input": "cache_write",
			"output":            "output",
			"reasoning_output":  "reasoning",
		}, "total", "Codex turn.token_usage reports input, cached_input, cache_write_input, output, and reasoning_output; total is not priced. cached_input is part of input (TokenUsage.non_cached_input). cache_write_input is subtracted from input as well; a negative remainder is not priced")
	case "logs codex.sse_event response.completed":
		return codexBuckets(tokens, map[string]string{
			"input_token_count":       "input",
			"cached_token_count":      "cache_read",
			"cache_write_token_count": "cache_write",
			"output_token_count":      "output",
			"reasoning_token_count":   "reasoning",
		}, "", "Codex response.completed counts are per Responses API call (the summary sums them and prices each call on its own). cached and cache_write are subtracted from input; reasoning is subtracted from output")
	case "traces SessionStep.attempt":
		return openCodeBuckets(tokens)
	case "traces " + genai.OperationChat, "metrics " + genai.MetricClientTokenUsage:
		return piBuckets(source, tokens)
	case "metrics grok_code.token.usage":
		return codexBuckets(tokens, map[string]string{
			"input":       "input",
			"output":      "output",
			"cache_read":  "cache_read",
			"cache_write": "cache_write",
			"reasoning":   "reasoning",
		}, "", "Live Grok Build 1.0.92 (2026-11-23) token types: cache_read is a subset of input and reasoning is a subset of output. 2.0.13 (Cursor login) confirmed those token types and metric names; cost.usage and cost_usd_micros were absent there, so sdf computes cost. OpenRouter base rates matched grok_code.cost.usage / api_request cost_usd_micros only under that overlap. Reasoning uses internal_reasoning when the catalog row has it, otherwise completion")
	case "logs grok_code.api_request":
		return codexBuckets(tokens, map[string]string{
			"input_tokens":          "input",
			"output_tokens":         "output",
			"cache_read_tokens":     "cache_read",
			"cache_creation_tokens": "cache_write",
			"reasoning_tokens":      "reasoning",
		}, "", "Live Grok Build api_request fields: cache_read_tokens is a subset of input_tokens, cache_creation_tokens (when present) is also subtracted from input, and reasoning_tokens is a subset of output_tokens. Reasoning uses internal_reasoning when the catalog row has it, otherwise completion")
	default:
		if source == "" {
			return nil, "", "token source is missing, so the counts were not priced"
		}
		return nil, "", fmt.Sprintf("no pricing rule for token source %q", source)
	}
}

type bucketSpec struct {
	name        string
	priceKey    string
	fallbackKey string
	conflictKey string
}

func disjoint(tokens map[string]float64, spec map[string]bucketSpec, method string) ([]bucket, string, string) {
	var keys []string
	for key := range tokens {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out []bucket
	for _, key := range keys {
		item, ok := spec[key]
		if !ok {
			return nil, "", fmt.Sprintf("token key %q is not part of this pricing rule", key)
		}
		amount, err := parseTokens(tokens[key])
		if err != nil {
			return nil, "", err.Error()
		}
		out = append(out, bucket{name: item.name, tokens: amount, priceKey: item.priceKey, fallbackKey: item.fallbackKey, conflictKey: item.conflictKey})
	}
	return out, method, ""
}

func codexBuckets(tokens map[string]float64, names map[string]string, ignore string, method string) ([]bucket, string, string) {
	values := map[string]*big.Rat{}
	for key, value := range tokens {
		if key == ignore {
			continue
		}
		label, ok := names[key]
		if !ok {
			return nil, "", fmt.Sprintf("token key %q is not part of this pricing rule", key)
		}
		amount, err := parseTokens(value)
		if err != nil {
			return nil, "", err.Error()
		}
		values[label] = amount
	}
	return overlapBuckets(values, method)
}

// IsModalityUsage reports whether label (a gen_ai.usage.* key without the
// prefix) is a per-modality breakdown such as text.input_tokens. It forwards
// to genai.IsModalityUsage, where the modality allowlist now lives.
//
// It stays here only so internal/summary does not change while the fix for
// issue #200 (which rewrites that code) is in flight; call
// genai.IsModalityUsage directly once that lands.
func IsModalityUsage(label string) bool {
	return genai.IsModalityUsage(label)
}

// renamedUsage marks OpenCode token keys that GenAI semconv renamed. When one
// of them shares a bucket with other keys, every key in that bucket is the
// same quantity under an old and a new name, so the largest count is priced.
var renamedUsage = map[string]bool{
	genai.UsageLabelCacheCreationInputTokens:           true,
	genai.UsageLabelCacheCreationInputTokensUnderscore: true,
	genai.UsageLabelReasoningOutputTokens:              true,
}

func openCodeBuckets(tokens map[string]float64) ([]bucket, string, string) {
	// gen_ai.usage.cache_read.input_tokens is the OpenTelemetry name for cache
	// reads included in input tokens. The summary has already summed the
	// per-request counts across SessionStep.attempt spans (issue #200), and
	// has already folded
	// gen_ai.usage.cache_creation.input_tokens (renamed to
	// cache_write.input_tokens in GenAI semconv v0.1.0) and reasoning_tokens
	// into the v0.1.0 names. The old names stay here as a defensive fallback,
	// so a caller that did not fold them still gets a price rather than
	// unknown.
	aliases := map[string]string{
		genai.UsageLabelInputTokens:                        "input",
		genai.UsageLabelOutputTokens:                       "output",
		genai.UsageLabelCacheReadInputTokens:               "cache_read",
		genai.UsageLabelCacheReadInputTokensUnderscore:     "cache_read",
		genai.UsageLabelCacheWriteInputTokens:              "cache_write",
		genai.UsageLabelCacheWriteInputTokensUnderscore:    "cache_write",
		genai.UsageLabelCacheCreationInputTokens:           "cache_write",
		genai.UsageLabelCacheCreationInputTokensUnderscore: "cache_write",
		genai.UsageLabelReasoningOutputTokens:              "reasoning",
		genai.UsageLabelReasoningTokens:                    "reasoning",
	}
	var keys []string
	for key := range tokens {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	groups := map[string][]string{}
	var informational []string
	for _, key := range keys {
		// A breakdown with a modality genai does not recognize is not
		// informational; it falls through to the alias lookup and leaves
		// the cost unknown rather than being skipped.
		if genai.IsModalityUsage(key) {
			informational = append(informational, key)
			continue
		}
		label, ok := aliases[key]
		if !ok {
			return nil, "", fmt.Sprintf("token key %q is not part of the OpenCode pricing rule", key)
		}
		groups[label] = append(groups[label], key)
	}
	values := map[string]*big.Rat{}
	var labels []string
	for label := range groups {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	for _, label := range labels {
		group := groups[label]
		renamed := false
		for _, key := range group {
			renamed = renamed || renamedUsage[key]
		}
		if len(group) > 1 && !renamed {
			return nil, "", fmt.Sprintf("token keys %q and %q would price %s twice", group[0], group[1], label)
		}
		// One key, or a semconv rename that reports the same quantity under
		// several names: price the largest count, never the sum. The result
		// does not depend on key order.
		for _, key := range group {
			amount, err := parseTokens(tokens[key])
			if err != nil {
				return nil, "", err.Error()
			}
			if values[label] == nil || amount.Cmp(values[label]) > 0 {
				values[label] = amount
			}
		}
	}
	for _, key := range informational {
		// A per-modality total label maps to the same bucket as the total.
		_, total, _ := genai.SplitModalityUsage(key)
		bucket := aliases[total]
		if values[bucket] == nil {
			return nil, "", fmt.Sprintf("per-modality key %q is present without the %s total, so the counts were not priced", key, bucket)
		}
	}
	method := "OpenCode input and cache totals are per-request sums; cache read and cache write are priced as subsets of input, and reasoning as a subset of output"
	if len(informational) > 0 {
		method += "; per-modality breakdown keys (" + strings.Join(informational, ", ") + ") are already part of the totals and are not priced again"
	}
	return overlapBuckets(values, method)
}

func piBuckets(source string, tokens map[string]float64) ([]bucket, string, string) {
	allowed := map[string]bucketSpec{}
	method := "Pi summarized tokens are input and output only; cache and reasoning attributes are excluded by the token rule and are not priced"
	if source == "metrics "+genai.MetricClientTokenUsage {
		allowed["input"] = bucketSpec{name: "input", priceKey: "prompt"}
		allowed["output"] = bucketSpec{name: "output", priceKey: "completion"}
		method = "Pi gen_ai.client.token.usage records input and output only; cache and reasoning are not on this metric and are not priced"
	} else {
		allowed[genai.UsageLabelInputTokens] = bucketSpec{name: "input", priceKey: "prompt"}
		allowed[genai.UsageLabelOutputTokens] = bucketSpec{name: "output", priceKey: "completion"}
	}
	return disjoint(tokens, allowed, method)
}

func overlapBuckets(values map[string]*big.Rat, method string) ([]bucket, string, string) {
	input := values["input"]
	output := values["output"]
	cacheRead := values["cache_read"]
	cacheWrite := values["cache_write"]
	reasoning := values["reasoning"]
	if input == nil && (cacheRead != nil || cacheWrite != nil) {
		return nil, "", "cache tokens are present without an input total, so they were not priced"
	}
	if output == nil && reasoning != nil {
		return nil, "", "reasoning tokens are present without an output total, so they were not priced"
	}
	zero := new(big.Rat)
	if input == nil {
		input = zero
	}
	if output == nil {
		output = zero
	}
	if cacheRead == nil {
		cacheRead = zero
	}
	if cacheWrite == nil {
		cacheWrite = zero
	}
	if reasoning == nil {
		reasoning = zero
	}
	billableInput := new(big.Rat).Sub(input, cacheRead)
	billableInput.Sub(billableInput, cacheWrite)
	if billableInput.Sign() < 0 {
		return nil, "", "cache read plus cache write exceeds input, so the counts were not priced"
	}
	billableOutput := new(big.Rat).Sub(output, reasoning)
	if billableOutput.Sign() < 0 {
		return nil, "", "reasoning exceeds output, so the counts were not priced"
	}
	return []bucket{
		{name: "input", tokens: billableInput, priceKey: "prompt"},
		{name: "output", tokens: billableOutput, priceKey: "completion"},
		{name: "cache_read", tokens: cacheRead, priceKey: "input_cache_read"},
		{name: "cache_write", tokens: cacheWrite, priceKey: "input_cache_write", conflictKey: "input_cache_write_1h"},
		{name: "reasoning", tokens: reasoning, priceKey: "internal_reasoning", fallbackKey: "completion"},
	}, method, ""
}

func uniqueModels(models []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" || seen[model] {
			continue
		}
		seen[model] = true
		out = append(out, model)
	}
	return out
}

func parseTokens(value float64) (*big.Rat, error) {
	text := strconv.FormatFloat(value, 'f', -1, 64)
	return parseDecimal(text)
}

func parseDecimal(text string) (*big.Rat, error) {
	rat := new(big.Rat)
	if _, ok := rat.SetString(text); !ok {
		return nil, fmt.Errorf("not a decimal: %s", text)
	}
	return rat, nil
}

// decimalString renders rat as a plain decimal. The bool is false when the
// value is not a terminating decimal, which Price reports as unknown rather
// than rounding to a made-up place.
func decimalString(rat *big.Rat) (string, bool) {
	if rat.Sign() == 0 {
		return "0", true
	}
	neg := rat.Sign() < 0
	num := new(big.Int).Abs(rat.Num())
	den := new(big.Int).Set(rat.Denom())
	two := factor(den, 2)
	five := factor(den, 5)
	if den.Cmp(big.NewInt(1)) != 0 {
		return "", false
	}
	scale := two
	if five > scale {
		scale = five
	}
	if scale > 24 {
		return "", false
	}
	scaled := new(big.Int).Set(num)
	if scale > two {
		scaled.Mul(scaled, new(big.Int).Exp(big.NewInt(2), big.NewInt(int64(scale-two)), nil))
	}
	if scale > five {
		scaled.Mul(scaled, new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(scale-five)), nil))
	}
	digits := scaled.String()
	var text string
	if scale == 0 {
		text = digits
	} else if len(digits) <= scale {
		digits = strings.Repeat("0", scale-len(digits)+1) + digits
		point := len(digits) - scale
		text = digits[:point] + "." + strings.TrimRight(digits[point:], "0")
	} else {
		point := len(digits) - scale
		frac := strings.TrimRight(digits[point:], "0")
		text = digits[:point]
		if frac != "" {
			text += "." + frac
		}
	}
	if neg {
		text = "-" + text
	}
	return text, true
}

func factor(n *big.Int, p int64) int {
	base := big.NewInt(p)
	count := 0
	mod := new(big.Int)
	for {
		mod.Mod(n, base)
		if mod.Sign() != 0 {
			return count
		}
		n.Quo(n, base)
		count++
	}
}
