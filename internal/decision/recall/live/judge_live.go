package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall"
	"github.com/paulpham157/sdf/internal/decision/recall/judge"
	"github.com/paulpham157/sdf/internal/store"
)

const (
	schemaCase  = "sdf.decision.recall.case/v1"
	judgePrompt = judge.PromptVersion
)

// JudgeBlock is the LLM labeling for a scenario, an agent, or the run.
// Decisions and Links include the exact matcher's hits plus pairs the
// judge added. Calls are responses that validated. Invalid responses
// are counted and are not hits.
type JudgeBlock struct {
	Provider        string       `json:"provider,omitempty"`
	Model           string       `json:"model,omitempty"`
	Prompt          string       `json:"prompt,omitempty"`
	Decisions       Ratio        `json:"decisions"`
	Links           Ratio        `json:"links"`
	Calls           int          `json:"calls"`
	CacheHits       int          `json:"cache_hits"`
	Invalid         int          `json:"invalid"`
	Classifications []ClassTally `json:"classifications,omitempty"`
	Errors          []string     `json:"errors,omitempty"`
}

// ClassTally counts one model label. CountsLabel is the class implied
// by the counts after accepted pairs are added. The model label is kept
// when the two differ.
type ClassTally struct {
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	CountsLabel string `json:"counts_label,omitempty"`
	Runs        int    `json:"runs"`
}

type judgedRun struct {
	decisions   recall.Metric
	links       recall.Metric
	invalid     bool
	reason      string
	cacheHit    bool
	kind        string
	label       string
	countsLabel string
}

type judgeAcc struct {
	calls, cacheHits, invalid int
	decL, decR, decH          int
	linkL, linkR, linkH       int
	class                     map[string]int
	errors                    []string
}

func (j *judgeAcc) add(r *judgedRun) {
	if r == nil {
		return
	}
	if r.invalid {
		j.invalid++
		if r.reason != "" && len(j.errors) < 8 {
			j.errors = append(j.errors, r.reason)
		}
		return
	}
	j.calls++
	if r.cacheHit {
		j.cacheHits++
	}
	j.decL += r.decisions.Labeled
	j.decR += r.decisions.Recorded
	j.decH += r.decisions.Hits
	j.linkL += r.links.Labeled
	j.linkR += r.links.Recorded
	j.linkH += r.links.Hits
	if r.kind == "" {
		return
	}
	if j.class == nil {
		j.class = map[string]int{}
	}
	j.class[r.kind+"\x00"+r.label+"\x00"+r.countsLabel]++
}

func (j *judgeAcc) merge(o judgeAcc) {
	j.calls += o.calls
	j.cacheHits += o.cacheHits
	j.invalid += o.invalid
	j.decL += o.decL
	j.decR += o.decR
	j.decH += o.decH
	j.linkL += o.linkL
	j.linkR += o.linkR
	j.linkH += o.linkH
	for k, n := range o.class {
		if j.class == nil {
			j.class = map[string]int{}
		}
		j.class[k] += n
	}
	for _, e := range o.errors {
		if len(j.errors) < 8 {
			j.errors = append(j.errors, e)
		}
	}
}

func (j judgeAcc) block() *JudgeBlock {
	if j.calls == 0 && j.invalid == 0 {
		return nil
	}
	b := &JudgeBlock{
		Decisions:       newRatio(j.decL, j.decR, j.decH),
		Links:           newRatio(j.linkL, j.linkR, j.linkH),
		Calls:           j.calls,
		CacheHits:       j.cacheHits,
		Invalid:         j.invalid,
		Classifications: j.tallies(),
	}
	if len(j.errors) > 0 {
		b.Errors = append([]string(nil), j.errors...)
	}
	return b
}

func (j judgeAcc) tallies() []ClassTally {
	if len(j.class) == 0 {
		return nil
	}
	keys := make([]string, 0, len(j.class))
	for k := range j.class {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ClassTally, 0, len(keys))
	for _, k := range keys {
		parts := strings.Split(k, "\x00")
		if len(parts) != 3 {
			continue
		}
		out = append(out, ClassTally{Kind: parts[0], Label: parts[1], CountsLabel: parts[2], Runs: j.class[k]})
	}
	return out
}

func judgeFromBlock(b *JudgeBlock) judgeAcc {
	if b == nil {
		return judgeAcc{}
	}
	j := judgeAcc{
		calls:     b.Calls,
		cacheHits: b.CacheHits,
		invalid:   b.Invalid,
		decL:      b.Decisions.Labeled,
		decR:      b.Decisions.Recorded,
		decH:      b.Decisions.Hits,
		linkL:     b.Links.Labeled,
		linkR:     b.Links.Recorded,
		linkH:     b.Links.Hits,
		errors:    append([]string(nil), b.Errors...),
	}
	for _, t := range b.Classifications {
		if j.class == nil {
			j.class = map[string]int{}
		}
		j.class[t.Kind+"\x00"+t.Label+"\x00"+t.CountsLabel] += t.Runs
	}
	return j
}

func attachJudge(ctx context.Context, opt Options, agentID, db string, fx recall.Fixture, det recall.ScenarioResult, runIndex int) *judgedRun {
	if opt.JudgeRunner == nil {
		return nil
	}
	st, err := store.Open(db)
	if err != nil {
		return invalidJudge(err.Error(), opt.Key)
	}
	g, err := decision.Load(st)
	_ = st.Close()
	if err != nil {
		return invalidJudge(err.Error(), opt.Key)
	}
	cas, err := judge.FromGraph(fx, g, det)
	if err != nil {
		return invalidJudge(err.Error(), opt.Key)
	}
	if opt.OutDir != "" {
		_ = writeSavedCase(opt.OutDir, agentID, runIndex, cas)
	}
	out, err := opt.JudgeRunner.Judge(ctx, cas)
	if err != nil {
		return invalidJudge(err.Error(), opt.Key)
	}
	return judgedFrom(out, opt.Key)
}

func judgedFrom(out judge.Outcome, key string) *judgedRun {
	if out.Invalid {
		return invalidJudge(out.InvalidReason, key)
	}
	return &judgedRun{
		decisions:   out.Decisions,
		links:       out.Links,
		cacheHit:    out.CacheHit,
		kind:        out.Classification.Kind,
		label:       out.Classification.Label,
		countsLabel: out.CountsLabel,
	}
}

func invalidJudge(reason, key string) *judgedRun {
	return &judgedRun{invalid: true, reason: oneLine(redact(reason, key))}
}

func oneLine(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

type savedCase struct {
	Schema   string     `json:"schema"`
	Agent    string     `json:"agent"`
	Scenario string     `json:"scenario"`
	Run      int        `json:"run"`
	Case     judge.Case `json:"case"`
}

func writeSavedCase(out, agent string, run int, cas judge.Case) error {
	agent = filepath.Base(agent)
	scenario := filepath.Base(cas.Scenario)
	if agent == "." || agent == string(filepath.Separator) || scenario == "." || scenario == string(filepath.Separator) {
		return errors.New("case path is empty")
	}
	dir := filepath.Join(out, "cases", agent, scenario)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(savedCase{
		Schema: schemaCase, Agent: agent, Scenario: cas.Scenario, Run: run, Case: cas,
	}, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(filepath.Join(dir, strconv.Itoa(run)+".json"), body, 0o600)
}

// JudgeCaseDir labels every saved case under dir. The report's overall
// counts are the exact matcher. Judge is the second set.
func JudgeCaseDir(ctx context.Context, opt Options, runner judge.Runner) (Report, error) {
	if runner == nil {
		return Report{}, errors.New("judge client is nil")
	}
	info, err := os.Stat(opt.JudgeCases)
	if err != nil || !info.IsDir() {
		return Report{}, fmt.Errorf("--judge-cases %q is not a directory", opt.JudgeCases)
	}
	var files []string
	err = filepath.WalkDir(opt.JudgeCases, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "judge-cache" && path != opt.JudgeCases {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".json") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return Report{}, errors.New("no judge cases")
	}
	type key struct{ agent, scenario string }
	acc := map[key]*scenarioAcc{}
	var order []key
	maxK := 0
	for _, path := range files {
		saved, err := readSavedCase(path)
		if err != nil {
			return Report{}, fmt.Errorf("%s: %w", path, err)
		}
		agent := saved.Agent
		if agent == "" {
			agent = "cases"
		}
		k := key{agent, saved.Case.Scenario}
		if acc[k] == nil {
			acc[k] = &scenarioAcc{}
			order = append(order, k)
		}
		out, err := runner.Judge(ctx, saved.Case)
		var jr *judgedRun
		if err != nil {
			jr = invalidJudge(err.Error(), opt.Key)
		} else {
			jr = judgedFrom(out, opt.Key)
		}
		acc[k].add(resultFromCase(saved.Case), false, jr)
		if saved.Run+1 > maxK {
			maxK = saved.Run + 1
		}
	}
	byAgent := map[string]*AgentReport{}
	var agents []string
	for _, k := range order {
		ar := byAgent[k.agent]
		if ar == nil {
			ar = &AgentReport{ID: k.agent, Name: k.agent, Status: statusMeasured}
			byAgent[k.agent] = ar
			agents = append(agents, k.agent)
		}
		ar.Scenarios = append(ar.Scenarios, acc[k].snapshot(k.scenario))
	}
	rep := Report{
		Schema:        schemaLive,
		Source:        "cases",
		Model:         opt.JudgeModel,
		K:             maxK,
		OpenAIBase:    opt.OpenAIBase,
		AnthropicBase: opt.AnthropicBase,
	}
	var grand counts
	var grandJudge judgeAcc
	for _, id := range agents {
		ar := byAgent[id]
		sortScenarios(ar.Scenarios)
		var c counts
		var j judgeAcc
		for _, sc := range ar.Scenarios {
			c.merge(countsFromScenario(sc))
			j.merge(judgeFromBlock(sc.Judge))
		}
		pair := c.pair()
		ar.Overall = &pair
		ar.Judge = j.block()
		rep.Agents = append(rep.Agents, *ar)
		grand.merge(c)
		grandJudge.merge(j)
	}
	if len(rep.Agents) > 0 {
		pair := grand.pair()
		rep.Overall = &pair
	}
	if block := grandJudge.block(); block != nil {
		block.Provider = opt.JudgeProvider
		block.Model = opt.JudgeModel
		block.Prompt = judgePrompt
		rep.Judge = block
	}
	return rep, nil
}

func readSavedCase(path string) (savedCase, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return savedCase{}, err
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	var saved savedCase
	if err := dec.Decode(&saved); err != nil {
		return savedCase{}, err
	}
	if saved.Schema != schemaCase {
		return savedCase{}, fmt.Errorf("schema %q", saved.Schema)
	}
	if err := saved.Case.Check(); err != nil {
		return savedCase{}, err
	}
	if saved.Scenario != "" && saved.Scenario != saved.Case.Scenario {
		return savedCase{}, errors.New("scenario does not match the case")
	}
	return saved, nil
}

func resultFromCase(c judge.Case) recall.ScenarioResult {
	linkH := len(c.Labels.Links) - len(c.Deterministic.MissedLinks)
	if linkH < 0 {
		linkH = 0
	}
	return recall.ScenarioResult{
		Name:      c.Scenario,
		Decisions: recall.NewMetric(len(c.Labels.Decisions), len(c.Recorded.Decisions), len(c.Deterministic.MatchedDecisions)),
		Links:     recall.NewMetric(len(c.Labels.Links), len(c.Recorded.Links), linkH),
	}
}

func writeJudgeSection(b *strings.Builder, r Report) {
	if r.Judge == nil {
		return
	}
	b.WriteString("## LLM judge\n\n")
	b.WriteString("These scores sit beside the deterministic table. Hits are the exact-matcher hits plus pairs the judge accepted. A response that fails validation is invalid and is not a hit. The deterministic scores are unchanged.\n\n")
	fmt.Fprintf(b, "Provider `%s`. Model `%s`. Rubric `%s`. Calls %d. Cache hits %d. Invalid %d.\n\n",
		r.Judge.Provider, r.Judge.Model, r.Judge.Prompt, r.Judge.Calls, r.Judge.CacheHits, r.Judge.Invalid)
	b.WriteString("| Agent | Scenario | Decision recall | Wilson 95% | Decision precision | Link recall | Wilson 95% | Link precision | Calls | Invalid | Classification |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, a := range r.Agents {
		for _, sc := range a.Scenarios {
			if sc.Judge == nil {
				continue
			}
			writeJudgeRow(b, a.ID, sc.Name, sc.Judge)
		}
	}
	writeJudgeRow(b, "all", "overall", r.Judge)
	b.WriteString("\n")
	var errs []string
	for _, a := range r.Agents {
		for _, sc := range a.Scenarios {
			if sc.Judge == nil {
				continue
			}
			for _, e := range sc.Judge.Errors {
				if len(errs) < 8 {
					errs = append(errs, a.ID+" "+sc.Name+": "+e)
				}
			}
		}
	}
	if len(errs) > 0 {
		b.WriteString("Judge errors:\n\n")
		for _, e := range errs {
			fmt.Fprintf(b, "- %s\n", escapeCell(e))
		}
		b.WriteString("\n")
	}
}

func writeJudgeRow(b *strings.Builder, agent, scenario string, block *JudgeBlock) {
	if block == nil {
		return
	}
	dRec, dWil, dPr := fmtRatio(block.Decisions)
	lRec, lWil, lPr := fmtRatio(block.Links)
	fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s | %s | %s | %d | %d | %s |\n",
		agent, scenario, dRec, dWil, dPr, lRec, lWil, lPr, block.Calls, block.Invalid, escapeCell(formatClasses(block.Classifications)))
}

func formatClasses(t []ClassTally) string {
	if len(t) == 0 {
		return ""
	}
	parts := make([]string, 0, len(t))
	for _, c := range t {
		parts = append(parts, fmt.Sprintf("%s:%s/%s×%d", c.Kind, c.Label, c.CountsLabel, c.Runs))
	}
	return strings.Join(parts, ", ")
}
