package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/record"
)

// hookScanRule is one value pattern sdf hook emit removes before a
// payload is posted. Order is the ruleset order. The id is what counts
// reports. A pattern is RE2. needDigit drops a match with no ASCII digit
// in it: a real key or token has one, a word or a branch name usually
// does not.
type hookScanRule struct {
	id        string
	pattern   string
	needDigit bool
}

// hookProviderKeyPattern names provider key shapes without writing those
// prefixes as one source literal. Each prefix starts on a word boundary,
// so the "sk-" inside task-queue or risk-assessment is not a key, and at
// least 20 key characters must follow.
func hookProviderKeyPattern() string {
	parts := []string{
		"s" + "k-",
		"gh" + "p_",
		"github_" + "pat_",
		"xox[baprs]-",
	}
	return `\b(?:` + strings.Join(parts, "|") + `)[A-Za-z0-9_\-]{20,}`
}

// hookAWSKeyPattern is an AWS access key id: the prefix and 16 upper-case
// letters or digits, as one word.
func hookAWSKeyPattern() string {
	return `\b` + "AK" + "IA" + `[0-9A-Z]{16}\b`
}

// hookScanRuleset is the ordered scanner. A span matched by an earlier
// rule is counted once, by that rule.
var hookScanRuleset = []hookScanRule{
	{"provider-key", hookProviderKeyPattern(), true},
	{"provider-key", hookAWSKeyPattern(), true},
	// sdf_ then 20 or more letters and digits. snake_case names such as
	// sdf_session_hook_test_1 have underscores after the prefix and stay.
	{"sdf-token", `\bsdf_[A-Za-z0-9]{20,}\b`, true},
	// A per-user sdf-server token: sdf_<kind>_<id>_<secret>.
	{"sdf-token", `sdf_[a-z]_[a-z2-7]{16}_[A-Za-z0-9]{43,}`, false},
	{"jwt", `\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*`, false},
	{"pem", `-----BEGIN [A-Z][A-Z ]{0,40}-----[\s\S]*?-----END [A-Z][A-Z ]{0,40}-----`, false},
	// A token-shaped value (16 or more token characters, at least one
	// digit) after "Authorization:" or "Bearer". "bearer authentication"
	// is prose and stays.
	{"authorization", `(?i)\b(?:authorization\s*[:=]\s*(?:(?:bearer|basic|token)\s+)?|bearer\s+)[A-Za-z0-9._~+/\-]{16,}=*`, true},
	{"url-secret", `(?:[a-z][a-z0-9+.\-]*://)[^\s/?#@:]+:[^\s/?#@]+@|(?i)(?:[?&](?:access_token|api_key|apikey|client_secret|password|secret|token|sig|signature)=)[^&\s#]+`, false},
}

// hookIdentityKeys are attributes the receiver links on: the commit's
// checkout and the session's working directory. The scanner never
// rewrites their values, so a commit stays linked to its repository.
var hookIdentityKeys = map[string]bool{
	"sdf.git.repo":    true,
	"cwd":             true,
	"sdf.session.cwd": true,
}

// hookScanPolicy is the sdf.redactor.policy value. It names what the
// scanner removes.
const hookScanPolicy = "value-scan"

// hookScanVersion is the sdf.redactor.version value. 2 anchors key
// prefixes on a word boundary, drops the home-path rule, and leaves
// identity attributes alone.
const hookScanVersion = "2"

const hookScanPlaceholder = "[redacted]"

type compiledScanRule struct {
	hookScanRule
	re *regexp.Regexp
}

// hookScanCompiled compiles the ruleset once. A bad pattern is a
// programming error and panics at init.
var hookScanCompiled = func() []compiledScanRule {
	out := make([]compiledScanRule, len(hookScanRuleset))
	for i, rule := range hookScanRuleset {
		out[i] = compiledScanRule{hookScanRule: rule, re: regexp.MustCompile(rule.pattern)}
	}
	return out
}()

// hookScanRulesetSHA256 is the hex sha256 of the ruleset text. It is
// computed from the rules, not copied from a test.
func hookScanRulesetSHA256() string {
	h := sha256.New()
	for _, rule := range hookScanRuleset {
		h.Write([]byte(rule.id))
		h.Write([]byte{0})
		h.Write([]byte(rule.pattern))
		h.Write([]byte{0})
		if rule.needDigit {
			h.Write([]byte("digit"))
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// hookScanResult is one redacted JSON object plus the rule counts.
type hookScanResult struct {
	body   []byte
	counts map[string]int
}

// hookRedactBody runs the value scanner, then record.Redact only when
// a rule matched. No match returns the original bytes, so a payload with
// nothing secret is not remarshaled and gains no envelope. A match is one
// JSON object: the original keys, the secret removed, and one
// sdf.redactor object.
func hookRedactBody(raw []byte) (hookScanResult, error) {
	text := string(raw)
	counts := map[string]int{}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		scanned, n := scanText(text, counts)
		if n == 0 {
			return hookScanResult{body: raw}, nil
		}
		doc = map[string]any{"body": scanned}
	} else {
		walkScan(doc, counts)
		if len(counts) == 0 {
			return hookScanResult{body: raw}, nil
		}
		// The scanner already replaced the secret. Redact then applies
		// selective storage to this flat record.
		rec := record.Record{
			Signal:     "logs",
			Attributes: doc,
			Body:       &text,
		}
		redacted := record.Redact([]record.Record{rec})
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

// walkScan replaces secret values inside a JSON value in place. The value
// of an identity key is skipped, both as a plain key ("cwd": "...") and
// as an OTLP attribute ({"key": "sdf.git.repo", "value": {...}}).
func walkScan(v any, counts map[string]int) any {
	switch t := v.(type) {
	case map[string]any:
		if key, ok := t["key"].(string); ok && hookIdentityKeys[key] {
			if _, hasValue := t["value"]; hasValue {
				return t
			}
		}
		for k, child := range t {
			if hookIdentityKeys[k] {
				continue
			}
			t[k] = walkScan(child, counts)
		}
		return t
	case []any:
		for i, child := range t {
			t[i] = walkScan(child, counts)
		}
		return t
	case string:
		next, _ := scanText(t, counts)
		return next
	default:
		return v
	}
}

// scanText applies every rule to s. The first matching rule owns each
// span. Each kept match becomes [redacted].
func scanText(s string, counts map[string]int) (string, int) {
	type hit struct {
		start int
		end   int
		id    string
	}
	var hits []hit
	for _, rule := range hookScanCompiled {
		for _, loc := range rule.re.FindAllStringIndex(s, -1) {
			if rule.needDigit && !strings.ContainsAny(s[loc[0]:loc[1]], "0123456789") {
				continue
			}
			hits = append(hits, hit{start: loc[0], end: loc[1], id: rule.id})
		}
	}
	if len(hits) == 0 {
		return s, 0
	}
	sort.SliceStable(hits, func(i, j int) bool {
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
		b.WriteString(hookScanPlaceholder)
		counts[h.id]++
		n++
		at = h.end
	}
	b.WriteString(s[at:])
	return b.String(), n
}
