package live

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall"
)

const (
	schemaAB = "sdf.decision.recall.ab/v1"
	// z95 is the 95% standard-normal quantile, the same constant as
	// decision.Wilson95.
	z95 = 1.959963984540054
)

// Comparison is an A/B of two live recall reports. Delta is candidate
// minus baseline. Deterministic metrics always appear. Judge metrics
// appear when either report ran the judge, and they do not replace the
// deterministic rows.
type Comparison struct {
	Schema    string `json:"schema"`
	Baseline  Side   `json:"baseline"`
	Candidate Side   `json:"candidate"`
	Rows      []Row  `json:"rows"`
}

// Side names one report.
type Side struct {
	Name   string `json:"name"`
	Model  string `json:"model"`
	K      int    `json:"k"`
	Scored int    `json:"scored"`
}

// Row is one metric in one scope. A nil rate means the denominator was
// zero. Significant95 is a two-sided two-proportion z-test at 95%, or
// a nonzero delta whose standard error is zero. BaselineVariance and
// CandidateVariance are p(1-p)/n. DeltaSE is the square root of their sum.
type Row struct {
	Metric            string                   `json:"metric"`
	Scope             string                   `json:"scope"`
	Baseline          *float64                 `json:"baseline"`
	Candidate         *float64                 `json:"candidate"`
	Delta             *float64                 `json:"delta"`
	BaselineHits      int                      `json:"baseline_hits"`
	BaselineN         int                      `json:"baseline_n"`
	CandidateHits     int                      `json:"candidate_hits"`
	CandidateN        int                      `json:"candidate_n"`
	BaselineScored    int                      `json:"baseline_scored"`
	CandidateScored   int                      `json:"candidate_scored"`
	BaselineVariance  *float64                 `json:"baseline_variance"`
	CandidateVariance *float64                 `json:"candidate_variance"`
	DeltaSE           *float64                 `json:"delta_se"`
	Z                 *float64                 `json:"z"`
	Significant95     bool                     `json:"significant_95"`
	WilsonOverlap     *bool                    `json:"wilson_overlap"`
	BaselineWilson    *decision.WilsonInterval `json:"baseline_wilson"`
	CandidateWilson   *decision.WilsonInterval `json:"candidate_wilson"`
}

type pool struct {
	scored              int
	decL, decR, decH    int
	linkL, linkR, linkH int
}

func (p pool) add(o pool) pool {
	p.scored += o.scored
	p.decL += o.decL
	p.decR += o.decR
	p.decH += o.decH
	p.linkL += o.linkL
	p.linkR += o.linkR
	p.linkH += o.linkH
	return p
}

// CompareFiles reads two JSON reports. Each file is a live report
// (sdf.decision.recall.live/v1) or a harness report
// (sdf.decision.recall.harness/v1). A harness report is one pipeline,
// scored once per fixture. Its pipeline name is the comparison's model,
// and k is 1.
func CompareFiles(basePath, candPath string) (Comparison, error) {
	base, err := loadReport(basePath)
	if err != nil {
		return Comparison{}, err
	}
	cand, err := loadReport(candPath)
	if err != nil {
		return Comparison{}, err
	}
	return Compare(filepath.Base(basePath), base, filepath.Base(candPath), cand), nil
}

func loadReport(path string) (Report, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	trim := bytes.TrimSpace(body)
	if len(trim) == 0 || trim[0] != '{' {
		return Report{}, fmt.Errorf("%s is not a JSON report; rerun with --json", path)
	}
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(trim, &head); err != nil {
		return Report{}, fmt.Errorf("%s: %w", path, err)
	}
	switch head.Schema {
	case schemaLive:
		return decodeLive(path, trim)
	case recall.Schema:
		h, err := recall.ParseReport(trim)
		if err != nil {
			return Report{}, fmt.Errorf("%s: %w", path, err)
		}
		return reportFromHarness(h), nil
	default:
		return Report{}, fmt.Errorf("%s schema %q", path, head.Schema)
	}
}

func decodeLive(path string, trim []byte) (Report, error) {
	dec := json.NewDecoder(bytes.NewReader(trim))
	dec.DisallowUnknownFields()
	var rep Report
	if err := dec.Decode(&rep); err != nil {
		return Report{}, fmt.Errorf("%s: %w", path, err)
	}
	if rep.Schema != schemaLive {
		return Report{}, fmt.Errorf("%s schema %q", path, rep.Schema)
	}
	return rep, nil
}

// reportFromHarness maps a labeled harness run onto the live report
// shape so Compare can score it. Both pipelines use the agent id
// "harness", so a skill-only file against an auto-link file compares
// in the overall and scenario rows rather than as two agents.
func reportFromHarness(h recall.Report) Report {
	scenarios := make([]ScenarioReport, 0, len(h.Scenarios))
	for _, sc := range h.Scenarios {
		scenarios = append(scenarios, ScenarioReport{
			Name:      sc.Name,
			Runs:      1,
			Scored:    1,
			Decisions: newRatio(sc.Decisions.Labeled, sc.Decisions.Recorded, sc.Decisions.Hits),
			Links:     newRatio(sc.Links.Labeled, sc.Links.Recorded, sc.Links.Hits),
		})
	}
	overall := RatioPair{
		Decisions: newRatio(h.Decisions.Labeled, h.Decisions.Recorded, h.Decisions.Hits),
		Links:     newRatio(h.Links.Labeled, h.Links.Recorded, h.Links.Hits),
		Runs:      len(h.Scenarios),
		Scored:    len(h.Scenarios),
	}
	return Report{
		Schema: schemaLive,
		Model:  h.Pipeline,
		K:      1,
		Agents: []AgentReport{{
			ID:        "harness",
			Name:      h.Pipeline,
			Status:    statusMeasured,
			Scenarios: scenarios,
			Overall:   &overall,
		}},
		Overall: &overall,
		Source:  "harness",
	}
}

// Compare builds the delta table. baseName and candName are labels,
// usually file names.
func Compare(baseName string, base Report, candName string, cand Report) Comparison {
	cmp := Comparison{
		Schema: schemaAB,
		Baseline: Side{
			Name: baseName, Model: base.Model, K: base.K, Scored: overallPool(base).scored,
		},
		Candidate: Side{
			Name: candName, Model: cand.Model, K: cand.K, Scored: overallPool(cand).scored,
		},
	}
	baseOverall := overallPool(base)
	candOverall := overallPool(cand)
	baseScen := scenarioPools(base, false)
	candScen := scenarioPools(cand, false)
	names := unionKeys(baseScen, candScen)
	addMetric := func(metric string, left, right pool, pick func(pool) (int, int)) {
		h1, n1 := pick(left)
		h2, n2 := pick(right)
		cmp.Rows = append(cmp.Rows, deltaRow(metric, "overall", h1, n1, h2, n2, left.scored, right.scored))
		for _, name := range names {
			h1, n1 = pick(baseScen[name])
			h2, n2 = pick(candScen[name])
			cmp.Rows = append(cmp.Rows, deltaRow(metric, "scenario/"+name, h1, n1, h2, n2, baseScen[name].scored, candScen[name].scored))
		}
	}
	for _, spec := range deterministicSpecs() {
		addMetric(spec.name, baseOverall, candOverall, spec.pick)
	}
	if multiAgent(base, cand) {
		ids := unionIDs(base, cand)
		baseAgent := agentPools(base, false)
		candAgent := agentPools(cand, false)
		for _, spec := range deterministicSpecs() {
			for _, id := range ids {
				h1, n1 := spec.pick(baseAgent[id])
				h2, n2 := spec.pick(candAgent[id])
				cmp.Rows = append(cmp.Rows, deltaRow(spec.name, "agent/"+id, h1, n1, h2, n2, baseAgent[id].scored, candAgent[id].scored))
			}
		}
	}
	if hasJudge(base) || hasJudge(cand) {
		bj, cj := judgePool(base), judgePool(cand)
		bjs, cjs := scenarioPools(base, true), scenarioPools(cand, true)
		jnames := unionKeys(bjs, cjs)
		for _, spec := range judgeSpecs() {
			h1, n1 := spec.pick(bj)
			h2, n2 := spec.pick(cj)
			cmp.Rows = append(cmp.Rows, deltaRow(spec.name, "overall", h1, n1, h2, n2, bj.scored, cj.scored))
			for _, name := range jnames {
				h1, n1 = spec.pick(bjs[name])
				h2, n2 = spec.pick(cjs[name])
				cmp.Rows = append(cmp.Rows, deltaRow(spec.name, "scenario/"+name, h1, n1, h2, n2, bjs[name].scored, cjs[name].scored))
			}
		}
	}
	return cmp
}

type metricSpec struct {
	name string
	pick func(pool) (hits, n int)
}

func deterministicSpecs() []metricSpec {
	return []metricSpec{
		{"decision_recall", func(p pool) (int, int) { return p.decH, p.decL }},
		{"decision_precision", func(p pool) (int, int) { return p.decH, p.decR }},
		{"link_recall", func(p pool) (int, int) { return p.linkH, p.linkL }},
		{"link_precision", func(p pool) (int, int) { return p.linkH, p.linkR }},
	}
}

func judgeSpecs() []metricSpec {
	return []metricSpec{
		{"judge_decision_recall", func(p pool) (int, int) { return p.decH, p.decL }},
		{"judge_decision_precision", func(p pool) (int, int) { return p.decH, p.decR }},
		{"judge_link_recall", func(p pool) (int, int) { return p.linkH, p.linkL }},
		{"judge_link_precision", func(p pool) (int, int) { return p.linkH, p.linkR }},
	}
}

func deltaRow(metric, scope string, h1, n1, h2, n2, scored1, scored2 int) Row {
	row := Row{
		Metric: metric, Scope: scope,
		BaselineHits: h1, BaselineN: n1, CandidateHits: h2, CandidateN: n2,
		BaselineScored: scored1, CandidateScored: scored2,
	}
	if n1 > 0 && h1 >= 0 && h1 <= n1 {
		p := float64(h1) / float64(n1)
		row.Baseline = &p
		v := p * (1 - p) / float64(n1)
		row.BaselineVariance = &v
		if w, ok := decision.Wilson95(h1, n1); ok {
			row.BaselineWilson = &w
		}
	}
	if n2 > 0 && h2 >= 0 && h2 <= n2 {
		p := float64(h2) / float64(n2)
		row.Candidate = &p
		v := p * (1 - p) / float64(n2)
		row.CandidateVariance = &v
		if w, ok := decision.Wilson95(h2, n2); ok {
			row.CandidateWilson = &w
		}
	}
	if row.Baseline == nil || row.Candidate == nil {
		return row
	}
	d := *row.Candidate - *row.Baseline
	row.Delta = &d
	se := math.Sqrt(*row.BaselineVariance + *row.CandidateVariance)
	row.DeltaSE = &se
	switch {
	case se == 0 && d == 0:
		z := 0.0
		row.Z = &z
	case se == 0:
		row.Significant95 = true
	default:
		z := d / se
		row.Z = &z
		if math.Abs(z) >= z95 {
			row.Significant95 = true
		}
	}
	if row.BaselineWilson != nil && row.CandidateWilson != nil {
		overlap := row.BaselineWilson.Low <= row.CandidateWilson.High && row.CandidateWilson.Low <= row.BaselineWilson.High
		row.WilsonOverlap = &overlap
	}
	return row
}

func overallPool(r Report) pool {
	if r.Overall == nil {
		return pool{}
	}
	o := r.Overall
	return pool{
		scored: o.Scored,
		decL:   o.Decisions.Labeled, decR: o.Decisions.Recorded, decH: o.Decisions.Hits,
		linkL: o.Links.Labeled, linkR: o.Links.Recorded, linkH: o.Links.Hits,
	}
}

func scenarioPools(r Report, useJudge bool) map[string]pool {
	out := map[string]pool{}
	for _, a := range r.Agents {
		if a.Status != statusMeasured && a.Status != "" {
			continue
		}
		for _, sc := range a.Scenarios {
			if useJudge {
				if sc.Judge == nil {
					continue
				}
				out[sc.Name] = out[sc.Name].add(poolFromBlock(sc.Judge))
				continue
			}
			out[sc.Name] = out[sc.Name].add(pool{
				scored: sc.Scored,
				decL:   sc.Decisions.Labeled, decR: sc.Decisions.Recorded, decH: sc.Decisions.Hits,
				linkL: sc.Links.Labeled, linkR: sc.Links.Recorded, linkH: sc.Links.Hits,
			})
		}
	}
	return out
}

func agentPools(r Report, useJudge bool) map[string]pool {
	out := map[string]pool{}
	for _, a := range r.Agents {
		if a.Status != statusMeasured {
			continue
		}
		if useJudge {
			out[a.ID] = poolFromBlock(a.Judge)
			continue
		}
		if a.Overall == nil {
			out[a.ID] = pool{}
			continue
		}
		out[a.ID] = pool{
			scored: a.Overall.Scored,
			decL:   a.Overall.Decisions.Labeled, decR: a.Overall.Decisions.Recorded, decH: a.Overall.Decisions.Hits,
			linkL: a.Overall.Links.Labeled, linkR: a.Overall.Links.Recorded, linkH: a.Overall.Links.Hits,
		}
	}
	return out
}

func judgePool(r Report) pool {
	if r.Judge != nil {
		return poolFromBlock(r.Judge)
	}
	var p pool
	for _, a := range r.Agents {
		for _, sc := range a.Scenarios {
			p = p.add(poolFromBlock(sc.Judge))
		}
	}
	return p
}

func poolFromBlock(b *JudgeBlock) pool {
	if b == nil {
		return pool{}
	}
	return pool{
		scored: b.Calls,
		decL:   b.Decisions.Labeled, decR: b.Decisions.Recorded, decH: b.Decisions.Hits,
		linkL: b.Links.Labeled, linkR: b.Links.Recorded, linkH: b.Links.Hits,
	}
}

func hasJudge(r Report) bool {
	if r.Judge != nil && (r.Judge.Calls > 0 || r.Judge.Invalid > 0) {
		return true
	}
	for _, a := range r.Agents {
		if a.Judge != nil && (a.Judge.Calls > 0 || a.Judge.Invalid > 0) {
			return true
		}
		for _, sc := range a.Scenarios {
			if sc.Judge != nil && (sc.Judge.Calls > 0 || sc.Judge.Invalid > 0) {
				return true
			}
		}
	}
	return false
}

func multiAgent(a, b Report) bool {
	return len(unionIDs(a, b)) > 1
}

func unionIDs(a, b Report) []string {
	seen := map[string]bool{}
	var ids []string
	for _, rep := range []Report{a, b} {
		for _, ag := range rep.Agents {
			if ag.Status != statusMeasured || seen[ag.ID] {
				continue
			}
			seen[ag.ID] = true
			ids = append(ids, ag.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

func unionKeys(a, b map[string]pool) []string {
	seen := map[string]bool{}
	var keys []string
	for k := range a {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range b {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// Markdown is the readable delta table.
func (c Comparison) Markdown() string {
	var b strings.Builder
	b.WriteString("# Decision recall A/B\n\n")
	fmt.Fprintf(&b, "Baseline `%s` model `%s` k=%d scored=%d. Candidate `%s` model `%s` k=%d scored=%d.\n\n",
		c.Baseline.Name, c.Baseline.Model, c.Baseline.K, c.Baseline.Scored,
		c.Candidate.Name, c.Candidate.Model, c.Candidate.K, c.Candidate.Scored)
	b.WriteString("Delta is candidate minus baseline. A positive recall delta is a gain. ")
	b.WriteString("Significant at 95% is a two-sided two-proportion z-test, |z| >= 1.959964, or a nonzero delta whose standard error is 0. ")
	b.WriteString("The standard error is the square root of the sum of the two binomial variances p(1-p)/n. Those variances are in the JSON. ")
	b.WriteString("Wilson overlap is whether the two 95% Wilson intervals meet. ")
	b.WriteString("Rows named judge_ are the LLM labels and do not replace the deterministic rows. ")
	b.WriteString("A judge row's scored count is the number of validated judge calls.\n\n")
	b.WriteString("| Metric | Scope | Baseline | Candidate | Delta | SE | z | 95% | Wilson overlap |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, row := range c.Rows {
		sig := "no"
		if row.Significant95 {
			sig = "yes"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
			row.Metric, row.Scope, fmtRate(row.Baseline), fmtRate(row.Candidate), fmtDelta(row.Delta),
			fmtRate(row.DeltaSE), fmtRate(row.Z), sig, fmtOverlap(row.WilsonOverlap))
	}
	b.WriteString("\n")
	return b.String()
}

// JSON is the indented comparison.
func (c Comparison) JSON() (string, error) {
	body, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	return string(body) + "\n", nil
}

func fmtRate(v *float64) string {
	if v == nil {
		return "undefined"
	}
	return fmt.Sprintf("%.6f", *v)
}

func fmtDelta(v *float64) string {
	if v == nil {
		return "undefined"
	}
	if *v > 0 {
		return fmt.Sprintf("+%.6f", *v)
	}
	return fmt.Sprintf("%.6f", *v)
}

func fmtOverlap(v *bool) string {
	if v == nil {
		return "undefined"
	}
	if *v {
		return "yes"
	}
	return "no"
}
