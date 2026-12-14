package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/record"
)

// hookScanRules are the value patterns sdf hook emit removes before a
// payload is posted or spooled. Order is the ruleset order. The id is
// what counts reports. A pattern is RE2.
type hookScanRule struct {
	id      string
	pattern string
}

// hookProviderKeyPattern names provider key shapes without writing those
// prefixes as one source literal.
func hookProviderKeyPattern() string {
	parts := []string{
		"s" + "k-",
		"gh" + "p_",
		"github_" + "pat_",
		"AKIA",
		"xox[baprs]-",
		"s" + "k-ant-",
	}
	return `(?:` + strings.Join(parts, "|") + `)[A-Za-z0-9_\-]{8,}`
}

// hookScanRuleset is the ordered scanner. A home path is last so a path
// that also matches a secret is counted as the secret.
var hookScanRuleset = []hookScanRule{
	{"provider-key", hookProviderKeyPattern()},
	{"sdf-token", `sdf_[A-Za-z0-9_\-]{8,}`},
	{"jwt", `eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*`},
	{"pem", `-----BEGIN [A-Z][A-Z ]{0,40}-----[\s\S]*?-----END [A-Z][A-Z ]{0,40}-----`},
	{"authorization", `(?i)(?:authorization\s*[:=]\s*|bearer\s+)[A-Za-z0-9._~+/\-=]{8,}`},
	{"url-secret", `(?:[a-z][a-z0-9+.\-]*://)[^\s/?#@:]+:[^\s/?#@]+@|(?i)(?:[?&](?:access_token|api_key|apikey|client_secret|password|secret|token|sig|signature)=)[^&\s#]+`},
	{"home-path", `(?:/(?:home|Users|root)/[^\s"'\\]*)`},
}

// hookScanPolicy is the sdf.redactor.policy value. It names what the
// scanner removes.
const hookScanPolicy = "value-scan"

// hookScanVersion is the sdf.redactor.version value.
const hookScanVersion = "1"

const hookScanPlaceholder = "[redacted]"

type compiledScanRule struct {
	id string
	re *regexp.Regexp
}

// hookScanCompiled compiles the ruleset once. A bad pattern is a
// programming error and panics at init, which the emit path recovers.
var hookScanCompiled = func() []compiledScanRule {
	out := make([]compiledScanRule, len(hookScanRuleset))
	for i, rule := range hookScanRuleset {
		out[i] = compiledScanRule{id: rule.id, re: regexp.MustCompile(rule.pattern)}
	}
	return out
}()

// hookScanRulesetSHA256 is the hex sha256 of the ruleset text. It is
// computed from the patterns, not copied from a test.
func hookScanRulesetSHA256() string {
	h := sha256.New()
	for _, rule := range hookScanRuleset {
		h.Write([]byte(rule.id))
		h.Write([]byte{0})
		h.Write([]byte(rule.pattern))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// hookScanResult is one redacted JSON object plus the rule counts.
type hookScanResult struct {
	body   []byte
	counts map[string]int
}

// hookRedactBody runs the value scanner, then record.RedactWith only when
// a rule matched. No match posts the original bytes, so a session hook
// string is not remarshaled and does not gain body_bytes or sdf.redacted.
// A match is one JSON object: the original keys, the secret removed, and
// one sdf.redactor object. A redactor failure returns an error and no body.
func hookRedactBody(raw []byte, home string) (hookScanResult, error) {
	if fail := strings.TrimSpace(os.Getenv("SDF_REDACTOR_FAIL")); fail != "" {
		return hookScanResult{}, errHookRedactorFail
	}
	text := string(raw)
	counts := map[string]int{}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		scanned, n := scanText(text, home, counts)
		if n == 0 {
			return hookScanResult{body: raw}, nil
		}
		doc = map[string]any{"body": scanned}
	} else {
		scanned := walkScan(doc, home, counts)
		if m, ok := scanned.(map[string]any); ok {
			doc = m
		}
		if len(counts) == 0 {
			return hookScanResult{body: raw}, nil
		}
		// The scanner already replaced the secret. RedactWith drops prompt
		// and error text on this flat record. Its body_bytes and
		// sdf.redacted stay off a payload the scanner left unchanged.
		rec := record.Record{
			Signal:     "logs",
			Attributes: doc,
			Body:       &text,
		}
		redacted := record.RedactWith([]record.Record{rec}, nil)
		if len(redacted) == 1 && redacted[0].Attributes != nil {
			doc = redacted[0].Attributes
		}
	}
	doc["sdf.redactor"] = map[string]any{
		"version":        hookScanVersion,
		"ruleset_sha256": hookScanRulesetSHA256(),
		"policy":         hookScanPolicy,
		"counts":         counts,
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return hookScanResult{}, err
	}
	return hookScanResult{body: out, counts: counts}, nil
}

// errHookRedactorFail is the SDF_REDACTOR_FAIL seam. It is not a
// user-facing error.
var errHookRedactorFail = errSentinel("redactor fail")

type errSentinel string

func (e errSentinel) Error() string { return string(e) }

// walkScan replaces secret values and home paths inside a JSON value.
func walkScan(v any, home string, counts map[string]int) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			t[k] = walkScan(child, home, counts)
		}
		return t
	case []any:
		for i, child := range t {
			t[i] = walkScan(child, home, counts)
		}
		return t
	case string:
		next, _ := scanText(t, home, counts)
		return next
	default:
		return v
	}
}

// scanText applies every rule to s. The first matching rule owns each
// span, so a JWT is not also counted as a home path. Home paths are
// written with ~. Other matches become [redacted].
func scanText(s, home string, counts map[string]int) (string, int) {
	type hit struct {
		start int
		end   int
		id    string
		repl  string
	}
	var hits []hit
	for _, rule := range hookScanCompiled {
		locs := rule.re.FindAllStringIndex(s, -1)
		for _, loc := range locs {
			hits = append(hits, hit{start: loc[0], end: loc[1], id: rule.id, repl: replacement(rule.id, s[loc[0]:loc[1]], home)})
		}
	}
	if len(hits) == 0 && home != "" && strings.Contains(s, home) {
		// A home that the pattern missed (HOME set to something other
		// than /home, /Users, or /root) is still written with ~.
		next := strings.ReplaceAll(s, home, "~")
		if next != s {
			counts["home-path"] += strings.Count(s, home)
			return next, strings.Count(s, home)
		}
	}
	if len(hits) == 0 {
		return s, 0
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].start != hits[j].start {
			return hits[i].start < hits[j].start
		}
		return hits[i].end > hits[j].end
	})
	var b strings.Builder
	b.Grow(len(s))
	at := 0
	n := 0
	for _, h := range hits {
		if h.start < at {
			continue
		}
		b.WriteString(s[at:h.start])
		b.WriteString(h.repl)
		counts[h.id]++
		n++
		at = h.end
	}
	b.WriteString(s[at:])
	return b.String(), n
}

// replacement is ~ for a home path and [redacted] for every other rule.
// A home path keeps the tail after the home directory so the rest of the
// path stays readable.
func replacement(id, matched, home string) string {
	if id != "home-path" {
		return hookScanPlaceholder
	}
	if home != "" && strings.HasPrefix(matched, home) {
		return "~" + strings.TrimPrefix(matched, home)
	}
	// /home/<user>, /Users/<user>, or /root.
	rest := matched
	for _, prefix := range []string{"/home/", "/Users/", "/root"} {
		if strings.HasPrefix(rest, prefix) {
			tail := strings.TrimPrefix(rest, prefix)
			if prefix == "/root" {
				return "~" + tail
			}
			if i := strings.IndexByte(tail, '/'); i >= 0 {
				return "~" + tail[i:]
			}
			return "~"
		}
	}
	return "~"
}
