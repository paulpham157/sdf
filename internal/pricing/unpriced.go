package pricing

import (
	"fmt"
	"strings"
)

// unpricedOpenRouterReason is the reason for a DeepSeek catalog id that
// publishes more than one rate. %q is the model id the caller reported.
// https://api-docs.deepseek.com/quick_start/pricing checked 2026-12-07.
const unpricedOpenRouterReason = "no single public price for model %q: DeepSeek publishes different peak and off-peak rates (V4.1 Flash cache miss $0.15 off-peak or $0.30 peak, cache hit $0.003 or $0.006, output $0.60 or $1.20 per 1M; V4 Pro $0.66/$1.32, $0.022/$0.044, $1.98/$3.96) (https://api-docs.deepseek.com/quick_start/pricing, checked 2026-12-07); sdf does not guess. Pass --prices with a catalog row to override"

// unpricedOpenRouterIDs are full catalog ids removed from the bundled
// snapshot, and dropped from an in-memory refresh cache, because DeepSeek
// publishes peak and off-peak rates. applyCatalogPolicy removes them from
// table "bundled" and "cache" (and from the suffix index) before Resolve.
// A --prices file that contains the id still prices it: that table skips
// the policy, and resolveDirect matches the exact id and an openrouter/
// prefix before this map. The map is checked before a unique suffix or an
// alias, so another row that shares the suffix cannot price the bare id.
//
// The suffix index keeps ":batch" on the key, so a bare id such as
// "deepseek-v4.1-flash-1017" does not select
// deepseek/deepseek-v4.1-flash-1017:batch. This map then supplies the
// reason, and the cost is unknown rather than that batch price.
var unpricedOpenRouterIDs = map[string]string{
	"deepseek/deepseek-v4.1-flash":          unpricedOpenRouterReason,
	"deepseek/deepseek-v4.1-flash-1017":     unpricedOpenRouterReason,
	"deepseek/deepseek-v4-flash":            unpricedOpenRouterReason,
	"deepseek/deepseek-v4-flash-vision-exp": unpricedOpenRouterReason,
	"deepseek/deepseek-v4-pro":              unpricedOpenRouterReason,
	"deepseek/deepseek-v4-pro-0813":         unpricedOpenRouterReason,
}

// unpricedOpenRouter reports a reason when reported is one of
// unpricedOpenRouterIDs, the same id with an "openrouter/" prefix stripped,
// or a bare id equal to the part after the vendor slash.
func unpricedOpenRouter(reported string) (string, bool) {
	if reason, ok := unpricedOpenRouterIDs[reported]; ok {
		return fmt.Sprintf(reason, reported), true
	}
	if rest, ok := strings.CutPrefix(reported, "openrouter/"); ok {
		if reason, ok := unpricedOpenRouterIDs[rest]; ok {
			return fmt.Sprintf(reason, reported), true
		}
	}
	if strings.Contains(reported, "/") {
		return "", false
	}
	for id, reason := range unpricedOpenRouterIDs {
		slash := strings.LastIndexByte(id, '/')
		if slash >= 0 && id[slash+1:] == reported {
			return fmt.Sprintf(reason, reported), true
		}
	}
	return "", false
}
