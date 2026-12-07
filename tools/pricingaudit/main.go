// Command pricingaudit compares bundled OpenRouter per-token prices with
// official vendor prices quoted in USD per 1M tokens.
//
// It is a read-only dev tool. It does not use the network and it does not
// modify the bundle or the reference file.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

const tokensPerMillion = 1_000_000

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pricingaudit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	bundlePath := fs.String("bundle", "internal/pricing/openrouter.json", "bundled OpenRouter catalog (USD per token)")
	refPath := fs.String("ref", "tools/pricingaudit/official.json", "official vendor prices (USD per 1M tokens)")
	threshold := fs.Float64("threshold", 2.0, "flag a row when its worst field ratio is strictly greater than this")
	format := fs.String("format", "text", "output format: text, markdown, or json")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	switch *format {
	case "text", "markdown", "json":
	default:
		fmt.Fprintf(stderr, "unknown format %q (want text, markdown, or json)\n", *format)
		return 2
	}
	if math.IsNaN(*threshold) || math.IsInf(*threshold, 0) {
		fmt.Fprintf(stderr, "threshold must be a finite number\n")
		return 2
	}

	rep, err := loadAndAudit(*bundlePath, *refPath, *threshold)
	if err != nil {
		fmt.Fprintf(stderr, "pricingaudit: %s\n", err)
		return 2
	}
	for _, id := range rep.absent {
		fmt.Fprintf(stderr, "warning: reference id not in bundle: %s\n", id)
	}
	if err := writeReport(stdout, *format, rep); err != nil {
		fmt.Fprintf(stderr, "pricingaudit: %s\n", err)
		return 2
	}
	if len(rep.mismatches) > 0 || len(rep.unpricedPresent) > 0 {
		return 1
	}
	return 0
}

type bundleFile struct {
	Models []bundleModel `json:"models"`
}

type bundleModel struct {
	ID      string          `json:"id"`
	Pricing json.RawMessage `json:"pricing"`
}

type refFile struct {
	Entries               []refEntry        `json:"entries"`
	NoSourceReasons       map[string]string `json:"no_source_reasons"`
	DefaultNoSourceReason string            `json:"default_no_source_reason"`
}

type refEntry struct {
	IDs       []string     `json:"ids"`
	Input     *float64     `json:"input"`
	Output    *float64     `json:"output"`
	CacheRead *float64     `json:"cache_read"`
	SourceURL string       `json:"source_url"`
	Retrieved string       `json:"retrieved"`
	Variants  []refVariant `json:"variants"`
	// Unpriced means the id is deliberately absent from the bundle. The
	// rates stay in the reference as documentation. A priced row with
	// this id is a failure.
	Unpriced bool `json:"unpriced"`
}

type refVariant struct {
	Label     string   `json:"label"`
	Kind      string   `json:"kind"`
	Input     *float64 `json:"input"`
	Output    *float64 `json:"output"`
	CacheRead *float64 `json:"cache_read"`
}

type optF struct {
	set bool
	v   float64
}

type prices struct {
	prompt     optF
	completion optF
	cache      optF
}

type rate struct {
	in, out, cache *float64
}

type field struct {
	name     string
	bundled  float64
	official float64
	ratio    float64
	inf      bool
	under    bool
}

type row struct {
	id          string
	fields      []field
	ratio       float64
	inf         bool
	direction   string
	sourceURL   string
	retrieved   string
	nearest     string
	kind        string
	exceeds     bool
	timeVarying bool
}

type kindGroup struct {
	kind string
	rows []row
}

type kindCount struct {
	kind  string
	count int
}

type sourceGroup struct {
	prefix string
	reason string
	ids    []string
}

type report struct {
	bundlePath      string
	refPath         string
	threshold       float64
	bundled         int
	withOfficial    int
	overrides       int
	matched         []row
	mismatches      []row
	timeVarying     []kindGroup
	kindCounts      []kindCount
	noSource        []sourceGroup
	absent          []string
	unpricedPresent []string
}

func loadAndAudit(bundlePath, refPath string, threshold float64) (report, error) {
	var bf bundleFile
	if err := readJSON(bundlePath, &bf); err != nil {
		return report{}, err
	}
	var rf refFile
	if err := readJSON(refPath, &rf); err != nil {
		return report{}, err
	}
	rep, err := audit(bf, rf, threshold)
	if err != nil {
		return report{}, err
	}
	rep.bundlePath = bundlePath
	rep.refPath = refPath
	return rep, nil
}

func readJSON(path string, dest any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, dest); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

func audit(bf bundleFile, rf refFile, threshold float64) (report, error) {
	idx := make(map[string]refEntry, len(rf.Entries))
	var refIDs []string
	for _, e := range rf.Entries {
		for _, id := range e.IDs {
			if _, ok := idx[id]; ok {
				return report{}, fmt.Errorf("reference id %q appears more than once", id)
			}
			idx[id] = e
			refIDs = append(refIDs, id)
		}
	}

	bundleIDs := make(map[string]struct{}, len(bf.Models))
	for _, m := range bf.Models {
		bundleIDs[m.ID] = struct{}{}
	}
	var absent []string
	var unpricedPresent []string
	for _, id := range refIDs {
		_, inBundle := bundleIDs[id]
		if idx[id].Unpriced {
			if inBundle {
				unpricedPresent = append(unpricedPresent, id)
			}
			continue
		}
		if !inBundle {
			absent = append(absent, id)
		}
	}
	sort.Strings(absent)
	sort.Strings(unpricedPresent)

	rep := report{
		threshold:       threshold,
		bundled:         len(bf.Models),
		absent:          absent,
		unpricedPresent: unpricedPresent,
		mismatches:      []row{},
		timeVarying:     []kindGroup{},
		noSource:        []sourceGroup{},
		matched:         []row{},
	}
	if rep.absent == nil {
		rep.absent = []string{}
	}
	if rep.unpricedPresent == nil {
		rep.unpricedPresent = []string{}
	}

	var noIDs []string
	var varying []row
	for _, m := range bf.Models {
		p, hasOverrides, err := parsePricing(m)
		if err != nil {
			return report{}, err
		}
		if hasOverrides {
			rep.overrides++
		}
		e, ok := idx[m.ID]
		if !ok {
			noIDs = append(noIDs, m.ID)
			continue
		}
		if e.Unpriced {
			continue
		}
		rep.withOfficial++
		row := compareModel(m.ID, p, e, threshold)
		rep.matched = append(rep.matched, row)
		if row.exceeds {
			rep.mismatches = append(rep.mismatches, row)
		}
		if row.timeVarying {
			varying = append(varying, row)
		}
	}

	sort.Slice(rep.matched, func(i, j int) bool {
		return rep.matched[i].id < rep.matched[j].id
	})
	sort.Slice(rep.mismatches, func(i, j int) bool {
		a, b := rep.mismatches[i], rep.mismatches[j]
		if a.inf != b.inf {
			return a.inf
		}
		if !a.inf && a.ratio != b.ratio {
			return a.ratio > b.ratio
		}
		return a.id < b.id
	})
	rep.timeVarying = groupVarying(varying)
	rep.kindCounts = countKinds(rep.timeVarying)
	rep.noSource = groupNoSource(noIDs, rf.NoSourceReasons, rf.DefaultNoSourceReason)
	return rep, nil
}

func parsePricing(m bundleModel) (prices, bool, error) {
	raw := bytes.TrimSpace(m.Pricing)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return prices{}, false, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return prices{}, false, fmt.Errorf("model %q pricing: %w", m.ID, err)
	}
	var p prices
	var err error
	if p.prompt, err = parseTokenPrice(m.ID, "prompt", obj["prompt"]); err != nil {
		return prices{}, false, err
	}
	if p.completion, err = parseTokenPrice(m.ID, "completion", obj["completion"]); err != nil {
		return prices{}, false, err
	}
	if p.cache, err = parseTokenPrice(m.ID, "input_cache_read", obj["input_cache_read"]); err != nil {
		return prices{}, false, err
	}
	has, err := overridesPresent(m.ID, obj["overrides"])
	if err != nil {
		return prices{}, false, err
	}
	return p, has, nil
}

func parseTokenPrice(id, field string, raw json.RawMessage) (optF, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return optF{}, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return optF{}, fmt.Errorf("model %q field %s: want a string", id, field)
	}
	if s == "" {
		return optF{}, fmt.Errorf("model %q field %s: empty", id, field)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return optF{}, fmt.Errorf("model %q field %s: %w", id, field, err)
	}
	return optF{set: true, v: v * tokensPerMillion}, nil
}

func overridesPresent(id string, raw json.RawMessage) (bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false, nil
	}
	if raw[0] != '[' {
		return false, fmt.Errorf("model %q field overrides: want an array", id)
	}
	return true, nil
}

func compareModel(id string, p prices, e refEntry, threshold float64) row {
	type cand struct {
		label string
		kind  string
		rate  rate
	}
	cands := []cand{{
		label: "base",
		rate:  rate{in: e.Input, out: e.Output, cache: e.CacheRead},
	}}
	for _, v := range e.Variants {
		cands = append(cands, cand{
			label: v.Label,
			kind:  v.Kind,
			rate:  rate{in: v.Input, out: v.Output, cache: v.CacheRead},
		})
	}

	var best row
	var bestKind string
	have := false
	for _, c := range cands {
		fields := compareRate(p, c.rate)
		ratio, inf, dir := summarize(fields)
		cur := row{
			fields:    fields,
			ratio:     ratio,
			inf:       inf,
			direction: dir,
			nearest:   c.label,
		}
		if !have || nearer(cur, best) {
			best = cur
			bestKind = c.kind
			have = true
		}
	}
	best.id = id
	best.sourceURL = e.SourceURL
	best.retrieved = e.Retrieved
	best.exceeds = len(best.fields) > 0 && (best.inf || best.ratio > threshold)
	if len(e.Variants) == 0 {
		best.nearest = ""
		return best
	}
	best.timeVarying = true
	if bestKind != "" {
		best.kind = bestKind
	} else {
		best.kind = sharedKind(e.Variants)
	}
	return best
}

func sharedKind(vs []refVariant) string {
	if len(vs) == 0 {
		return ""
	}
	k := vs[0].Kind
	for _, v := range vs[1:] {
		if v.Kind != k {
			return vs[0].Kind
		}
	}
	return k
}

func compareRate(p prices, r rate) []field {
	var out []field
	if p.prompt.set && r.in != nil {
		out = append(out, cmpField("input", p.prompt.v, *r.in))
	}
	if p.completion.set && r.out != nil {
		out = append(out, cmpField("output", p.completion.v, *r.out))
	}
	if p.cache.set && r.cache != nil {
		out = append(out, cmpField("cache_read", p.cache.v, *r.cache))
	}
	return out
}

// cmpField reports max(b/o, o/b). One side zero and the other not is an
// infinite mismatch. Both zero is an exact match.
func cmpField(name string, b, o float64) field {
	f := field{name: name, bundled: b, official: o}
	switch {
	case b == 0 && o == 0:
		f.ratio = 1
	case b == 0 || o == 0:
		f.inf = true
		f.under = b < o
	default:
		r := b / o
		if inv := o / b; inv > r {
			r = inv
		}
		// Per-token decimals scaled by 1e6 are not exact in float64
		// (0.0000001*1e6/0.2 is 2.0000000000000004). Round before the
		// ratio is stored or compared with the strict threshold.
		f.ratio = math.Round(r*1e9) / 1e9
		f.under = b < o
	}
	return f
}

func summarize(fields []field) (ratio float64, inf bool, dir string) {
	if len(fields) == 0 {
		return 0, false, "over"
	}
	worst := fields[0]
	for _, f := range fields[1:] {
		if fieldWorse(f, worst) {
			worst = f
		}
	}
	dir = "over"
	if worst.under {
		dir = "under"
	}
	if worst.inf {
		return math.Inf(1), true, dir
	}
	return worst.ratio, false, dir
}

func fieldWorse(a, b field) bool {
	if a.inf != b.inf {
		return a.inf
	}
	if a.inf {
		return false
	}
	return a.ratio > b.ratio
}

// nearer reports whether a is a closer rate than b. Equal ratios keep b,
// so the base rate wins a tie against a later variant.
func nearer(a, b row) bool {
	aOK := len(a.fields) > 0
	bOK := len(b.fields) > 0
	if aOK != bOK {
		return aOK
	}
	if !aOK {
		return false
	}
	if a.inf != b.inf {
		return !a.inf
	}
	if a.inf {
		return false
	}
	return a.ratio < b.ratio
}

func groupVarying(rows []row) []kindGroup {
	if len(rows) == 0 {
		return []kindGroup{}
	}
	sort.Slice(rows, func(i, j int) bool {
		ri, si := kindRank(rows[i].kind)
		rj, sj := kindRank(rows[j].kind)
		if ri != rj {
			return ri < rj
		}
		if si != sj {
			return si < sj
		}
		return rows[i].id < rows[j].id
	})
	var groups []kindGroup
	for _, row := range rows {
		if len(groups) == 0 || groups[len(groups)-1].kind != row.kind {
			groups = append(groups, kindGroup{kind: row.kind})
		}
		g := &groups[len(groups)-1]
		g.rows = append(g.rows, row)
	}
	return groups
}

func kindRank(kind string) (int, string) {
	switch kind {
	case "peak_offpeak":
		return 0, kind
	case "scheduled_change":
		return 1, kind
	default:
		return 2, kind
	}
}

func countKinds(groups []kindGroup) []kindCount {
	n := map[string]int{}
	for _, g := range groups {
		n[g.kind] = len(g.rows)
	}
	out := []kindCount{
		{kind: "peak_offpeak", count: n["peak_offpeak"]},
		{kind: "scheduled_change", count: n["scheduled_change"]},
	}
	var extra []string
	for k := range n {
		if k != "peak_offpeak" && k != "scheduled_change" {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		out = append(out, kindCount{kind: k, count: n[k]})
	}
	return out
}

func groupNoSource(ids []string, reasons map[string]string, def string) []sourceGroup {
	type acc struct {
		prefix string
		reason string
		ids    []string
	}
	byKey := map[string]*acc{}
	var keys []string
	for _, id := range ids {
		prefix, reason := matchReason(id, reasons, def)
		key := prefix + "\x00" + reason
		g, ok := byKey[key]
		if !ok {
			g = &acc{prefix: prefix, reason: reason}
			byKey[key] = g
			keys = append(keys, key)
		}
		g.ids = append(g.ids, id)
	}
	sort.Strings(keys)
	out := make([]sourceGroup, 0, len(keys))
	for _, key := range keys {
		g := byKey[key]
		sort.Strings(g.ids)
		out = append(out, sourceGroup{prefix: g.prefix, reason: g.reason, ids: g.ids})
	}
	return out
}

// matchReason picks the longest no_source_reasons prefix. Otherwise the
// vendor prefix (text through the first slash) gets the default reason.
func matchReason(id string, reasons map[string]string, def string) (prefix, reason string) {
	best := ""
	for p := range reasons {
		if p != "" && strings.HasPrefix(id, p) && len(p) > len(best) {
			best = p
		}
	}
	if best != "" {
		return best, reasons[best]
	}
	if i := strings.IndexByte(id, '/'); i >= 0 {
		return id[:i+1], def
	}
	return id, def
}

func (rep report) underOver() (under, over int) {
	for _, m := range rep.mismatches {
		if m.direction == "under" {
			under++
		} else {
			over++
		}
	}
	return under, over
}

func (rep report) varyingTotal() int {
	n := 0
	for _, g := range rep.timeVarying {
		n += len(g.rows)
	}
	return n
}

func (rep report) noSourceTotal() int {
	n := 0
	for _, g := range rep.noSource {
		n += len(g.ids)
	}
	return n
}

func writeReport(w io.Writer, format string, rep report) error {
	switch format {
	case "text":
		writeText(w, rep)
		return nil
	case "markdown":
		writeMarkdown(w, rep)
		return nil
	case "json":
		return writeJSON(w, rep)
	default:
		return fmt.Errorf("unknown format %q", format)
	}
}

func writeText(w io.Writer, rep report) {
	under, over := rep.underOver()
	fmt.Fprintf(w, "bundle: %s\n", rep.bundlePath)
	fmt.Fprintf(w, "reference: %s\n", rep.refPath)
	fmt.Fprintf(w, "\nsummary\n")
	fmt.Fprintf(w, "threshold: %s\n", formatNum(rep.threshold))
	fmt.Fprintf(w, "bundled rows: %d\n", rep.bundled)
	fmt.Fprintf(w, "rows with official source: %d\n", rep.withOfficial)
	fmt.Fprintf(w, "rows > threshold: %d (under %d, over %d)\n", len(rep.mismatches), under, over)
	fmt.Fprintf(w, "time-varying rows: %d (%s)\n", rep.varyingTotal(), formatKindCounts(rep.kindCounts))
	fmt.Fprintf(w, "rows with no official source: %d\n", rep.noSourceTotal())
	fmt.Fprintf(w, "rows with conditional overrides; base rate compared: %d\n", rep.overrides)
	fmt.Fprintf(w, "reference ids absent from bundle: %d\n", len(rep.absent))
	for _, id := range rep.absent {
		fmt.Fprintf(w, "  %s\n", id)
	}
	fmt.Fprintf(w, "unpriced ids present in bundle: %d\n", len(rep.unpricedPresent))
	for _, id := range rep.unpricedPresent {
		fmt.Fprintf(w, "  %s\n", id)
	}

	fmt.Fprintf(w, "\nrows differing by more than %sx\n", formatNum(rep.threshold))
	if len(rep.mismatches) == 0 {
		fmt.Fprintf(w, "  (none)\n")
	}
	for i, row := range rep.mismatches {
		if i > 0 {
			fmt.Fprintln(w)
		}
		writeTextRow(w, row, false)
	}

	fmt.Fprintf(w, "\ntime-varying official price\n")
	if len(rep.timeVarying) == 0 {
		fmt.Fprintf(w, "  (none)\n")
	}
	for _, g := range rep.timeVarying {
		fmt.Fprintf(w, "%s\n", kindTitle(g.kind))
		for i, row := range g.rows {
			if i > 0 {
				fmt.Fprintln(w)
			}
			writeTextRow(w, row, true)
		}
	}

	fmt.Fprintf(w, "\nno official source\n")
	if len(rep.noSource) == 0 {
		fmt.Fprintf(w, "  (none)\n")
	}
	for _, g := range rep.noSource {
		fmt.Fprintf(w, "%s (%d): %s\n", g.prefix, len(g.ids), g.reason)
		for _, id := range g.ids {
			fmt.Fprintf(w, "  %s\n", id)
		}
	}
}

func writeTextRow(w io.Writer, row row, showExceeds bool) {
	fmt.Fprintf(w, "id: %s\n", row.id)
	if row.nearest != "" {
		fmt.Fprintf(w, "  nearest: %s\n", row.nearest)
	}
	if showExceeds {
		fmt.Fprintf(w, "  exceeds_threshold: %t\n", row.exceeds)
	}
	fmt.Fprintf(w, "  ratio: %s\n", formatRowRatio(row))
	fmt.Fprintf(w, "  direction: %s\n", row.direction)
	fmt.Fprintf(w, "  source_url: %s\n", row.sourceURL)
	fmt.Fprintf(w, "  retrieved: %s\n", row.retrieved)
	for _, f := range row.fields {
		fmt.Fprintf(w, "  %s: bundled %s official %s ratio %s\n",
			f.name, formatNum(f.bundled), formatNum(f.official), formatFieldRatio(f))
	}
}

func writeMarkdown(w io.Writer, rep report) {
	under, over := rep.underOver()
	fmt.Fprintf(w, "# Pricing audit\n\n")
	fmt.Fprintf(w, "Bundle: `%s`\n\n", rep.bundlePath)
	fmt.Fprintf(w, "Reference: `%s`\n\n", rep.refPath)
	fmt.Fprintf(w, "## Summary\n\n")
	fmt.Fprintf(w, "| metric | count |\n| --- | ---: |\n")
	fmt.Fprintf(w, "| threshold | %s |\n", formatNum(rep.threshold))
	fmt.Fprintf(w, "| bundled rows | %d |\n", rep.bundled)
	fmt.Fprintf(w, "| rows with official source | %d |\n", rep.withOfficial)
	fmt.Fprintf(w, "| rows > threshold | %d |\n", len(rep.mismatches))
	fmt.Fprintf(w, "| under | %d |\n", under)
	fmt.Fprintf(w, "| over | %d |\n", over)
	fmt.Fprintf(w, "| time-varying rows | %d |\n", rep.varyingTotal())
	for _, k := range rep.kindCounts {
		fmt.Fprintf(w, "| %s | %d |\n", mdCell(k.kind), k.count)
	}
	fmt.Fprintf(w, "| rows with no official source | %d |\n", rep.noSourceTotal())
	fmt.Fprintf(w, "| rows with conditional overrides; base rate compared | %d |\n", rep.overrides)
	fmt.Fprintf(w, "| reference ids absent from bundle | %d |\n", len(rep.absent))
	fmt.Fprintf(w, "| unpriced ids present in bundle | %d |\n", len(rep.unpricedPresent))
	if len(rep.absent) > 0 {
		fmt.Fprintf(w, "\nAbsent reference ids: %s\n", joinIDs(rep.absent))
	}
	if len(rep.unpricedPresent) > 0 {
		fmt.Fprintf(w, "\nUnpriced ids present in the bundle: %s\n", joinIDs(rep.unpricedPresent))
	}

	fmt.Fprintf(w, "\n## Rows differing by more than %sx\n\n", formatNum(rep.threshold))
	if len(rep.mismatches) == 0 {
		fmt.Fprintf(w, "None.\n")
	} else {
		fmt.Fprintf(w, "| id | nearest | fields | ratio | direction | source | retrieved |\n")
		fmt.Fprintf(w, "| --- | --- | --- | ---: | --- | --- | --- |\n")
		for _, row := range rep.mismatches {
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s |\n",
				mdCell(row.id), mdCell(row.nearest), mdCell(formatFields(row)),
				formatRowRatio(row), row.direction, mdCell(row.sourceURL), mdCell(row.retrieved))
		}
	}

	fmt.Fprintf(w, "\n## Time-varying official price\n\n")
	if len(rep.timeVarying) == 0 {
		fmt.Fprintf(w, "None.\n")
	}
	for _, g := range rep.timeVarying {
		fmt.Fprintf(w, "### %s\n\n", kindTitle(g.kind))
		fmt.Fprintf(w, "| id | nearest | exceeds | ratio | direction | fields | source | retrieved |\n")
		fmt.Fprintf(w, "| --- | --- | --- | ---: | --- | --- | --- | --- |\n")
		for _, row := range g.rows {
			exceeds := "no"
			if row.exceeds {
				exceeds = "yes"
			}
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s | %s |\n",
				mdCell(row.id), mdCell(row.nearest), exceeds, formatRowRatio(row),
				row.direction, mdCell(formatFields(row)), mdCell(row.sourceURL), mdCell(row.retrieved))
		}
		fmt.Fprintln(w)
	}

	fmt.Fprintf(w, "\n## No official source\n\n")
	if len(rep.noSource) == 0 {
		fmt.Fprintf(w, "None.\n")
	}
	for _, g := range rep.noSource {
		fmt.Fprintf(w, "### `%s` (%d)\n\n", g.prefix, len(g.ids))
		fmt.Fprintf(w, "%s\n\n", g.reason)
		fmt.Fprintf(w, "%s\n\n", joinIDs(g.ids))
	}
}

func writeJSON(w io.Writer, rep report) error {
	under, over := rep.underOver()
	kinds := make([]kindCountJSON, 0, len(rep.kindCounts))
	for _, k := range rep.kindCounts {
		kinds = append(kinds, kindCountJSON{Kind: k.kind, Count: k.count})
	}
	groups := make([]kindGroupJSON, 0, len(rep.timeVarying))
	for _, g := range rep.timeVarying {
		gj := kindGroupJSON{Kind: g.kind, Rows: make([]rowJSON, 0, len(g.rows))}
		for _, row := range g.rows {
			gj.Rows = append(gj.Rows, rowToJSON(row, true))
		}
		groups = append(groups, gj)
	}
	noSrc := make([]sourceGroupJSON, 0, len(rep.noSource))
	for _, g := range rep.noSource {
		ids := append([]string(nil), g.ids...)
		noSrc = append(noSrc, sourceGroupJSON{
			Prefix: g.prefix,
			Reason: g.reason,
			Count:  len(g.ids),
			IDs:    ids,
		})
	}
	mism := make([]rowJSON, 0, len(rep.mismatches))
	for _, row := range rep.mismatches {
		mism = append(mism, rowToJSON(row, false))
	}
	absent := append([]string(nil), rep.absent...)
	doc := outJSON{
		Bundle:    rep.bundlePath,
		Reference: rep.refPath,
		Threshold: rep.threshold,
		Summary: summaryJSON{
			BundledRows:          rep.bundled,
			WithOfficialSource:   rep.withOfficial,
			OverThreshold:        len(rep.mismatches),
			Under:                under,
			Over:                 over,
			TimeVarying:          rep.varyingTotal(),
			TimeVaryingByKind:    kinds,
			NoOfficialSource:     rep.noSourceTotal(),
			ConditionalOverrides: rep.overrides,
			ReferenceIDsAbsent:   absent,
			UnpricedPresent:      append([]string(nil), rep.unpricedPresent...),
		},
		Mismatches:       mism,
		TimeVarying:      groups,
		NoOfficialSource: noSrc,
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

type outJSON struct {
	Bundle           string            `json:"bundle"`
	Reference        string            `json:"reference"`
	Threshold        float64           `json:"threshold"`
	Summary          summaryJSON       `json:"summary"`
	Mismatches       []rowJSON         `json:"mismatches"`
	TimeVarying      []kindGroupJSON   `json:"time_varying"`
	NoOfficialSource []sourceGroupJSON `json:"no_official_source"`
}

type summaryJSON struct {
	BundledRows          int             `json:"bundled_rows"`
	WithOfficialSource   int             `json:"with_official_source"`
	OverThreshold        int             `json:"over_threshold"`
	Under                int             `json:"under"`
	Over                 int             `json:"over"`
	TimeVarying          int             `json:"time_varying"`
	TimeVaryingByKind    []kindCountJSON `json:"time_varying_by_kind"`
	NoOfficialSource     int             `json:"no_official_source"`
	ConditionalOverrides int             `json:"conditional_overrides"`
	ReferenceIDsAbsent   []string        `json:"reference_ids_absent"`
	UnpricedPresent      []string        `json:"unpriced_present"`
}

type kindCountJSON struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

type kindGroupJSON struct {
	Kind string    `json:"kind"`
	Rows []rowJSON `json:"rows"`
}

type sourceGroupJSON struct {
	Prefix string   `json:"prefix"`
	Reason string   `json:"reason"`
	Count  int      `json:"count"`
	IDs    []string `json:"ids"`
}

type rowJSON struct {
	ID        string      `json:"id"`
	Nearest   string      `json:"nearest,omitempty"`
	Kind      string      `json:"kind,omitempty"`
	Exceeds   *bool       `json:"exceeds,omitempty"`
	Ratio     string      `json:"ratio"`
	Direction string      `json:"direction"`
	SourceURL string      `json:"source_url"`
	Retrieved string      `json:"retrieved"`
	Fields    []fieldJSON `json:"fields"`
}

type fieldJSON struct {
	Field    string `json:"field"`
	Bundled  string `json:"bundled"`
	Official string `json:"official"`
	Ratio    string `json:"ratio"`
}

func rowToJSON(row row, withExceeds bool) rowJSON {
	fields := make([]fieldJSON, 0, len(row.fields))
	for _, f := range row.fields {
		fields = append(fields, fieldJSON{
			Field:    f.name,
			Bundled:  formatNum(f.bundled),
			Official: formatNum(f.official),
			Ratio:    formatFieldRatio(f),
		})
	}
	out := rowJSON{
		ID:        row.id,
		Nearest:   row.nearest,
		Ratio:     formatRowRatio(row),
		Direction: row.direction,
		SourceURL: row.sourceURL,
		Retrieved: row.retrieved,
		Fields:    fields,
	}
	if row.timeVarying {
		out.Kind = row.kind
	}
	if withExceeds {
		v := row.exceeds
		out.Exceeds = &v
	}
	return out
}

func formatKindCounts(ks []kindCount) string {
	parts := make([]string, 0, len(ks))
	for _, k := range ks {
		parts = append(parts, fmt.Sprintf("%s %d", k.kind, k.count))
	}
	return strings.Join(parts, ", ")
}

func kindTitle(kind string) string {
	switch kind {
	case "peak_offpeak":
		return "peak/off-peak"
	case "scheduled_change":
		return "scheduled change"
	default:
		if kind == "" {
			return "unspecified"
		}
		return kind
	}
}

func formatFields(row row) string {
	parts := make([]string, 0, len(row.fields))
	for _, f := range row.fields {
		parts = append(parts, fmt.Sprintf("%s %s vs %s (%s)",
			f.name, formatNum(f.bundled), formatNum(f.official), formatFieldRatio(f)))
	}
	return strings.Join(parts, "; ")
}

func joinIDs(ids []string) string {
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = "`" + id + "`"
	}
	return strings.Join(quoted, ", ")
}

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func formatRowRatio(row row) string {
	if row.inf {
		return "inf"
	}
	return formatNum(row.ratio)
}

func formatFieldRatio(f field) string {
	if f.inf {
		return "inf"
	}
	return formatNum(f.ratio)
}

func formatNum(v float64) string {
	if v == 0 {
		return "0"
	}
	s := strconv.FormatFloat(v, 'f', 6, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "" || s == "-" {
		return "0"
	}
	return s
}
