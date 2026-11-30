package judge

import (
	"errors"

	"github.com/paulpham157/sdf/internal/decision/recall"
)

// Outcome is the judge's scores for one case. Decisions and Links count
// the exact matcher's hits plus the pairs this verdict added. They do
// not replace the exact matcher's own metric. Invalid is set when the
// model text could not be used, and then the metrics are zero.
type Outcome struct {
	Decisions       recall.Metric
	Links           recall.Metric
	Classification  Classification
	CountsLabel     string
	Agrees          bool
	CacheHit        bool
	Invalid         bool
	InvalidReason   string
	DecisionMatches []DecisionMatch
	LinkMatches     []LinkMatch
}

// Apply turns a validated verdict into judge metrics. Hits are the
// deterministic hits plus accepted new pairs. Recorded and labeled
// counts stay the case's counts.
func Apply(c Case, v Verdict) (Outcome, error) {
	if err := Validate(c, v); err != nil {
		return Outcome{}, err
	}
	addedDec := make([]DecisionMatch, 0)
	already := map[string]string{}
	for _, p := range c.Deterministic.MatchedDecisions {
		already[p.LabelID] = p.RecordedID
	}
	for _, m := range v.DecisionMatches {
		if _, ok := already[m.LabelID]; ok {
			continue
		}
		addedDec = append(addedDec, m)
	}
	paired := map[string]string{}
	for k, rec := range already {
		paired[k] = rec
	}
	for _, m := range addedDec {
		paired[m.LabelID] = m.RecordedID
	}
	missedLinks := map[string]bool{}
	for _, text := range c.Deterministic.MissedLinks {
		missedLinks[text] = true
	}
	addedLinks := make([]LinkMatch, 0)
	seen := map[string]bool{}
	for _, m := range v.LinkMatches {
		text := linkText(m.Commit, m.LabelDecision)
		if !missedLinks[text] || seen[text] {
			continue
		}
		seen[text] = true
		addedLinks = append(addedLinks, m)
	}
	decHits := len(c.Deterministic.MatchedDecisions) + len(addedDec)
	linkHits := len(c.Labels.Links) - len(c.Deterministic.MissedLinks) + len(addedLinks)
	if linkHits < 0 || decHits > len(c.Labels.Decisions) || linkHits > len(c.Labels.Links) {
		return Outcome{}, errors.New("judge hits exceed labels")
	}
	if len(c.Recorded.Decisions) < decHits || len(c.Recorded.Links) < linkHits {
		return Outcome{}, errors.New("judge hits exceed recorded rows")
	}
	out := Outcome{
		Decisions:       recall.NewMetric(len(c.Labels.Decisions), len(c.Recorded.Decisions), decHits),
		Links:           recall.NewMetric(len(c.Labels.Links), len(c.Recorded.Links), linkHits),
		Classification:  v.Classification,
		DecisionMatches: addedDec,
		LinkMatches:     addedLinks,
	}
	out.CountsLabel = countsLabel(c, decHits, linkHits, len(addedDec), len(addedLinks))
	out.Agrees = out.Classification.Label == out.CountsLabel
	return out, nil
}

// countsLabel is the class implied by the counts after accepted pairs
// are added. It is reported next to the model's label and does not
// overwrite it.
func countsLabel(c Case, decHits, linkHits, addedDec, addedLinks int) string {
	switch ExpectedKind(c.Scenario) {
	case KindReject:
		switch {
		case len(c.Labels.Decisions) > 0 && decHits == len(c.Labels.Decisions):
			return "rejection_recorded"
		case len(c.Recorded.Decisions) > 0:
			return "rejected_option_recorded"
		default:
			return "missing"
		}
	case KindMany:
		leftover := len(c.Deterministic.FalseLinks) - addedLinks
		if leftover < 0 {
			leftover = 0
		}
		switch {
		case len(c.Labels.Links) == 0 || (linkHits == 0 && leftover == 0):
			return "none"
		case leftover > 0:
			return "crossed"
		case linkHits == len(c.Labels.Links):
			return "complete"
		default:
			return "partial"
		}
	default:
		decCovered := len(c.Labels.Decisions) == 0 || decHits == len(c.Labels.Decisions)
		linkCovered := len(c.Labels.Links) == 0 || linkHits == len(c.Labels.Links)
		switch {
		case len(c.Labels.Decisions) == 0 && len(c.Labels.Links) == 0:
			return "matched"
		case decCovered && linkCovered && addedDec > 0:
			return "paraphrase"
		case decCovered && linkCovered && addedDec == 0 && len(c.Deterministic.FalseDecisions) == 0 && len(c.Deterministic.FalseLinks) == 0:
			return "matched"
		case decHits == 0 && linkHits == 0:
			return "unrelated"
		default:
			return "partial"
		}
	}
}
