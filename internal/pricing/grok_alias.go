package pricing

import (
	"fmt"
	"regexp"
	"strings"
)

// grokAliases maps a Grok Build TUI model id (`grok models`) onto a catalog
// id for the same model when punctuation or a preview suffix differs. Entries
// are used only after resolveDirect misses. That match is exact, then an
// openrouter/ prefix, then an unpriced id, then a unique suffix. The target
// is used only when it resolves uniquely. An unpriced target is refused
// inside resolveDirect, before its suffix.
//
// Sources (fetched 2026-12-07):
//
//	muse-wonder-1.0: Meta Model API id, standard rates $4/$20/$0.20 per 1M
//	  https://dev.meta.ai/docs/muse-wonder
//	  https://dev.meta.ai/docs/pricing-rate-limits
//	  The bundled OpenRouter row is meta/muse-wonder at the same rates.
//	glm-5p3-flash: official GLM-5.3-Flash rates on
//	  https://docs.z.ai/guides/overview/pricing ($0.15 / $0.03 / $0.50
//	  per 1M) match the bundled z-ai/glm-5.3-flash row. The non-flash
//	  Grok id glm-5p3 is not an alias of z-ai/glm-5.3: the catalog id is
//	  spelled differently, so official rates for that spelling live on
//	  the sourced id z-ai/glm-5p3. The bundled z-ai/glm-5.2 and
//	  z-ai/glm-5.3 rows are those same official rates ($1.40 / $0.26 /
//	  $4.40 per 1M), not a cheaper OpenRouter endpoint.
//	gemini-3.1-pro: official Gemini API id is gemini-3.1-pro-preview
//	  https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-1-pro
//	gemini-3-flash: official Gemini API id is gemini-3-flash-preview
//	  https://aistudio.google.com/docs/models/gemini-3-flash-preview
var grokAliases = map[string]string{
	"muse-wonder-1.0": "meta/muse-wonder",
	"glm-5p3-flash":   "z-ai/glm-5.3-flash",
	"gemini-3.1-pro":  "google/gemini-3.1-pro-preview",
	"gemini-3-flash":  "google/gemini-3-flash-preview",
}

// unpricedGrokIDs are `grok models` ids that sdf will not invent a price for.
// They are consulted only after a direct catalog match misses, so a user
// catalog passed with --prices can still price them.
var unpricedGrokIDs = map[string]string{
	"default":                 "model \"default\" is Grok Build's Auto alias and points at the account default (grok-4.7 on 2026-12-07); sdf does not price it because that target can change",
	"composer-2.5":            "no single public price for model \"composer-2.5\": Cursor/Grok Composer 2.5 publishes Standard ($0.50/$2.50 per 1M input/output) and Fast default ($3.00/$15.00 per 1M) (https://cursor.com/changelog/composer-2-5); the variant the TUI used is not in the OTEL stream, so sdf does not guess. Pass --prices with a catalog row to override",
	"deepseek-v41-flash-1017": "no single public price for model \"deepseek-v41-flash-1017\": DeepSeek V4.1 Flash (1017) publishes different peak and off-peak rates (cache miss $0.15 off-peak or $0.30 peak, cache hit $0.003 or $0.006, output $0.60 or $1.20 per 1M) (https://api-docs.deepseek.com/quick_start/pricing); sdf does not guess. Pass --prices with a catalog row to override",
}

// trailingDashVersion rewrites Grok-style dash versions such as
// claude-opus-5-5 to the dotted catalog suffix claude-opus-5.5. The last
// segment is limited to one or two digits so date-suffixed ids
// (claude-sonnet-4-5-20250929) are left alone.
var trailingDashVersion = regexp.MustCompile(`^(.+)-(\d+)-(\d{1,2})$`)

func dashVersionToDot(id string) string {
	m := trailingDashVersion.FindStringSubmatch(id)
	if m == nil {
		return id
	}
	return m[1] + "-" + m[2] + "." + m[3]
}

// resolveDirect matches an exact id, then an openrouter/ prefix, then
// refuses an unpriced OpenRouter id, then matches a unique suffix.
// The unpriced check runs before the suffix so a different row that shares
// the suffix cannot price a peak/off-peak id. Exact and openrouter/ prefix
// still win, so a --prices file that contains the catalog id prices that
// id. Alias paths call this function and get the same order.
// found is false only when there is no match and no reason.
func (c *Catalog) resolveDirect(reported string) (Match, string, bool) {
	if model, ok := c.Models[reported]; ok {
		return Match{Model: model, By: "exact", Reported: reported}, "", true
	}
	if rest, ok := strings.CutPrefix(reported, "openrouter/"); ok {
		if model, ok := c.Models[rest]; ok {
			return Match{Model: model, By: "openrouter_prefix", Reported: reported}, "", true
		}
	}
	if reason, ok := unpricedOpenRouter(reported); ok {
		return Match{}, reason, true
	}
	if !strings.Contains(reported, "/") {
		hits := c.suffix[reported]
		switch len(hits) {
		case 1:
			return Match{Model: c.Models[hits[0]], By: "unique_suffix", Reported: reported}, "", true
		case 0:
		default:
			shown := hits
			extra := ""
			if len(shown) > 5 {
				extra = fmt.Sprintf(" (%d more)", len(shown)-5)
				shown = shown[:5]
			}
			return Match{}, fmt.Sprintf("model %q matches more than one catalog id: %s%s", reported, strings.Join(shown, ", "), extra), true
		}
	}
	return Match{}, "", false
}

func aliasMatch(reported string, m Match, reason string) (Match, string) {
	if reason != "" {
		return Match{}, reason
	}
	m.By = "grok_alias"
	m.Reported = reported
	return m, ""
}
