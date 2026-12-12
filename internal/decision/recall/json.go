package recall

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
)

// Schema is the JSON schema of a labeled harness report.
const Schema = "sdf.decision.recall.harness/v1"

type fileReport struct {
	Schema    string         `json:"schema"`
	Pipeline  string         `json:"pipeline"`
	Scenarios []fileScenario `json:"scenarios"`
	Decisions fileMetric     `json:"decisions"`
	Links     fileMetric     `json:"links"`
}

type fileScenario struct {
	Name            string     `json:"name"`
	Decisions       fileMetric `json:"decisions"`
	Links           fileMetric `json:"links"`
	Matched         []IDPair   `json:"matched"`
	MissedDecisions []string   `json:"missed_decisions"`
	MissedLinks     []string   `json:"missed_links"`
	FalseDecisions  []string   `json:"false_decisions"`
	FalseLinks      []string   `json:"false_links"`
	UnverifiedLinks []string   `json:"unverified_links"`
}

type fileMetric struct {
	Labeled   int                      `json:"labeled"`
	Recorded  int                      `json:"recorded"`
	Hits      int                      `json:"hits"`
	Recall    *float64                 `json:"recall"`
	Precision *float64                 `json:"precision"`
	Wilson95  *decision.WilsonInterval `json:"wilson95"`
}

// JSON is the indented report. Counts are the measurement. Recall,
// precision, and the Wilson interval are derived from them.
func (r Report) JSON() (string, error) {
	body, err := json.MarshalIndent(fileFrom(r), "", "  ")
	if err != nil {
		return "", err
	}
	return string(body) + "\n", nil
}

// ParseReport reads a harness report. Hits and denominators are taken
// from the counts. The float fields are ignored and recomputed.
func ParseReport(body []byte) (Report, error) {
	trim := bytes.TrimSpace(body)
	if len(trim) == 0 || trim[0] != '{' {
		return Report{}, fmt.Errorf("harness report is not a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trim))
	dec.DisallowUnknownFields()
	var f fileReport
	if err := dec.Decode(&f); err != nil {
		return Report{}, err
	}
	if dec.More() {
		return Report{}, fmt.Errorf("harness report has trailing JSON")
	}
	if f.Schema != Schema {
		return Report{}, fmt.Errorf("harness report schema %q", f.Schema)
	}
	if strings.TrimSpace(f.Pipeline) == "" {
		return Report{}, fmt.Errorf("harness report pipeline is empty")
	}
	rep := Report{Pipeline: f.Pipeline, Scenarios: []ScenarioResult{}}
	for _, sc := range f.Scenarios {
		decM, err := metricFromFile(sc.Decisions)
		if err != nil {
			return Report{}, fmt.Errorf("scenario %s decisions: %w", sc.Name, err)
		}
		linkM, err := metricFromFile(sc.Links)
		if err != nil {
			return Report{}, fmt.Errorf("scenario %s links: %w", sc.Name, err)
		}
		rep.Scenarios = append(rep.Scenarios, ScenarioResult{
			Name:            sc.Name,
			Decisions:       decM,
			Links:           linkM,
			Matched:         nonNilPairs(sc.Matched),
			MissedDecisions: nonNil(sc.MissedDecisions),
			MissedLinks:     nonNil(sc.MissedLinks),
			FalseDecisions:  nonNil(sc.FalseDecisions),
			FalseLinks:      nonNil(sc.FalseLinks),
			UnverifiedLinks: nonNil(sc.UnverifiedLinks),
		})
	}
	decM, err := metricFromFile(f.Decisions)
	if err != nil {
		return Report{}, fmt.Errorf("decisions: %w", err)
	}
	linkM, err := metricFromFile(f.Links)
	if err != nil {
		return Report{}, fmt.Errorf("links: %w", err)
	}
	rep.Decisions = decM
	rep.Links = linkM
	return rep, nil
}

// Markdown is the human-readable table for one harness run.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Labeled decision recall\n\nPipeline `%s`.\n\n", r.Pipeline)
	b.WriteString("Recall is hits over labeled. Precision is hits over recorded. Both are undefined when the denominator is 0. Wilson 95% is the interval of recall.\n\n")
	b.WriteString("| | Labeled | Recorded | Hits | Recall | Precision | Wilson 95% |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	writeHarnessRow(&b, "Decisions", r.Decisions)
	writeHarnessRow(&b, "Commit links", r.Links)
	b.WriteString("\n")
	if len(r.Scenarios) > 0 {
		b.WriteString("| Scenario | Decision hits | Decision labeled | Link hits | Link labeled |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, sc := range r.Scenarios {
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", sc.Name, sc.Decisions.Hits, sc.Decisions.Labeled, sc.Links.Hits, sc.Links.Labeled)
		}
		b.WriteString("\n")
	}
	n := 0
	for _, sc := range r.Scenarios {
		n += len(sc.UnverifiedLinks)
	}
	fmt.Fprintf(&b, "Unverified commit links: %d\n", n)
	for _, sc := range r.Scenarios {
		for _, link := range sc.UnverifiedLinks {
			fmt.Fprintf(&b, "- %s (%s)\n", link, sc.Name)
		}
	}
	b.WriteString("\n")
	return b.String()
}

func writeHarnessRow(b *strings.Builder, name string, m Metric) {
	recall, prec, wilson := "undefined", "undefined", "undefined"
	if m.RecallDefined {
		recall = fmt.Sprintf("%.6f", m.Recall)
	}
	if m.PrecisionDefined {
		prec = fmt.Sprintf("%.6f", m.Precision)
	}
	if m.Wilson95 != nil {
		wilson = fmt.Sprintf("[%.6f, %.6f]", m.Wilson95.Low, m.Wilson95.High)
	}
	fmt.Fprintf(b, "| %s | %d | %d | %d | %s | %s | %s |\n", name, m.Labeled, m.Recorded, m.Hits, recall, prec, wilson)
}

func fileFrom(r Report) fileReport {
	f := fileReport{
		Schema:    Schema,
		Pipeline:  r.Pipeline,
		Scenarios: []fileScenario{},
		Decisions: fileMetricFrom(r.Decisions),
		Links:     fileMetricFrom(r.Links),
	}
	for _, sc := range r.Scenarios {
		f.Scenarios = append(f.Scenarios, fileScenario{
			Name:            sc.Name,
			Decisions:       fileMetricFrom(sc.Decisions),
			Links:           fileMetricFrom(sc.Links),
			Matched:         nonNilPairs(sc.Matched),
			MissedDecisions: nonNil(sc.MissedDecisions),
			MissedLinks:     nonNil(sc.MissedLinks),
			FalseDecisions:  nonNil(sc.FalseDecisions),
			FalseLinks:      nonNil(sc.FalseLinks),
			UnverifiedLinks: nonNil(sc.UnverifiedLinks),
		})
	}
	return f
}

func fileMetricFrom(m Metric) fileMetric {
	out := fileMetric{Labeled: m.Labeled, Recorded: m.Recorded, Hits: m.Hits, Wilson95: m.Wilson95}
	if m.RecallDefined {
		v := m.Recall
		out.Recall = &v
	}
	if m.PrecisionDefined {
		v := m.Precision
		out.Precision = &v
	}
	return out
}

func metricFromFile(m fileMetric) (Metric, error) {
	if m.Labeled < 0 || m.Recorded < 0 || m.Hits < 0 {
		return Metric{}, fmt.Errorf("negative count")
	}
	if m.Hits > m.Labeled || m.Hits > m.Recorded {
		return Metric{}, fmt.Errorf("hits %d exceed labeled %d or recorded %d", m.Hits, m.Labeled, m.Recorded)
	}
	return NewMetric(m.Labeled, m.Recorded, m.Hits), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilPairs(s []IDPair) []IDPair {
	if s == nil {
		return []IDPair{}
	}
	return s
}
