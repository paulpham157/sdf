package judge

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Verdict is the model's structured answer after validation.
type Verdict struct {
	DecisionMatches []DecisionMatch `json:"decision_matches"`
	LinkMatches     []LinkMatch     `json:"link_matches"`
	Classification  Classification  `json:"classification"`
}

// DecisionMatch pairs a missed label with an unmatched stored decision.
type DecisionMatch struct {
	LabelID    string `json:"label_id"`
	RecordedID string `json:"recorded_id"`
	Relation   string `json:"relation"`
	Reason     string `json:"reason"`
}

// LinkMatch pairs a missed labeled link with a stored commit link.
// Commit is the labeled SHA. RecordedDecision is the stored id paired
// with LabelDecision.
type LinkMatch struct {
	Commit           string `json:"commit"`
	LabelDecision    string `json:"label_decision"`
	RecordedDecision string `json:"recorded_decision"`
	Reason           string `json:"reason"`
}

// Classification is the rubric label for the scenario.
type Classification struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

// Parse reads one JSON object. A markdown fence is stripped. Trailing
// text and unknown fields are rejected.
func Parse(raw string) (Verdict, error) {
	raw = stripFence(raw)
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var v Verdict
	if err := dec.Decode(&v); err != nil {
		return Verdict{}, fmt.Errorf("judge JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Verdict{}, fmt.Errorf("judge JSON: trailing data")
	}
	if v.DecisionMatches == nil {
		v.DecisionMatches = []DecisionMatch{}
	}
	if v.LinkMatches == nil {
		v.LinkMatches = []LinkMatch{}
	}
	return v, nil
}

func stripFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	rest := s[3:]
	if i := strings.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[i+1:]
	} else {
		rest = ""
	}
	rest = strings.TrimSpace(rest)
	rest = strings.TrimSuffix(rest, "```")
	return strings.TrimSpace(rest)
}

// Validate checks the verdict against the case. A pair the exact
// matcher already accepted may be repeated and is ignored. Any other
// illegal pair rejects the whole verdict.
func Validate(c Case, v Verdict) error {
	if err := c.Check(); err != nil {
		return err
	}
	missed := map[string]bool{}
	for _, id := range c.Deterministic.MissedDecisions {
		missed[id] = true
	}
	falseDec := map[string]bool{}
	for _, id := range c.Deterministic.FalseDecisions {
		falseDec[id] = true
	}
	already := map[string]string{}
	for _, p := range c.Deterministic.MatchedDecisions {
		already[p.LabelID] = p.RecordedID
	}
	usedLabel := map[string]bool{}
	usedRec := map[string]bool{}
	paired := map[string]string{}
	for label, rec := range already {
		paired[label] = rec
		usedRec[rec] = true
	}
	for i, m := range v.DecisionMatches {
		if err := checkReason(m.Reason); err != nil {
			return fmt.Errorf("decision_matches[%d]: %w", i, err)
		}
		if m.Relation != RelParaphrase {
			return fmt.Errorf("decision_matches[%d]: relation %q", i, m.Relation)
		}
		if rec, ok := already[m.LabelID]; ok {
			if rec != m.RecordedID {
				return fmt.Errorf("decision_matches[%d]: label %s already matched to %s", i, m.LabelID, rec)
			}
			continue
		}
		if !missed[m.LabelID] {
			return fmt.Errorf("decision_matches[%d]: label %s is not an unmatched label", i, m.LabelID)
		}
		if !falseDec[m.RecordedID] {
			return fmt.Errorf("decision_matches[%d]: recorded %s is not an unmatched decision", i, m.RecordedID)
		}
		if usedLabel[m.LabelID] {
			return fmt.Errorf("decision_matches[%d]: label %s repeated", i, m.LabelID)
		}
		if usedRec[m.RecordedID] {
			return fmt.Errorf("decision_matches[%d]: recorded %s repeated", i, m.RecordedID)
		}
		usedLabel[m.LabelID] = true
		usedRec[m.RecordedID] = true
		paired[m.LabelID] = m.RecordedID
	}
	missedLinks := map[string]bool{}
	for _, text := range c.Deterministic.MissedLinks {
		missedLinks[text] = true
	}
	recLinks := map[string]bool{}
	for _, l := range c.Recorded.Links {
		recLinks[l.Commit+"\x00"+l.Decision] = true
	}
	seenLink := map[string]bool{}
	for i, m := range v.LinkMatches {
		if err := checkReason(m.Reason); err != nil {
			return fmt.Errorf("link_matches[%d]: %w", i, err)
		}
		text := linkText(m.Commit, m.LabelDecision)
		want, pairedOK := paired[m.LabelDecision]
		if !missedLinks[text] {
			labeled := false
			for _, l := range c.Labels.Links {
				if l.Commit == m.Commit && l.Decision == m.LabelDecision {
					labeled = true
					break
				}
			}
			if !labeled {
				return fmt.Errorf("link_matches[%d]: %s is not an unmatched labeled link", i, text)
			}
			if !pairedOK || want != m.RecordedDecision {
				return fmt.Errorf("link_matches[%d]: %s is not paired with recorded %s", i, m.LabelDecision, m.RecordedDecision)
			}
			continue
		}
		if !pairedOK || want != m.RecordedDecision {
			return fmt.Errorf("link_matches[%d]: %s is not paired with recorded %s", i, m.LabelDecision, m.RecordedDecision)
		}
		if !recLinks[m.Commit+"\x00"+m.RecordedDecision] {
			return fmt.Errorf("link_matches[%d]: recorded link is absent", i)
		}
		if seenLink[text] {
			return fmt.Errorf("link_matches[%d]: %s repeated", i, text)
		}
		seenLink[text] = true
	}
	kind := ExpectedKind(c.Scenario)
	if v.Classification.Kind != kind {
		return fmt.Errorf("classification.kind %q, want %s", v.Classification.Kind, kind)
	}
	if !allowedLabel(kind, v.Classification.Label) {
		return fmt.Errorf("classification.label %q", v.Classification.Label)
	}
	if err := checkReason(v.Classification.Reason); err != nil {
		return fmt.Errorf("classification: %w", err)
	}
	return nil
}

func checkReason(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return fmt.Errorf("reason is empty")
	}
	if utf8.RuneCountInString(s) > 400 {
		return fmt.Errorf("reason is longer than 400 characters")
	}
	for _, r := range s {
		if r == '\n' || r == '\r' || (unicode.IsControl(r) && r != '\t') {
			return fmt.Errorf("reason has a line break")
		}
	}
	return nil
}
