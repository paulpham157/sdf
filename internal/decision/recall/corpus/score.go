package corpus

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall"
)

// ScoreReport is recall and precision against reviewed labels. A session
// whose review is not accept, or that still has a pending item, is
// counted in Unreviewed and is not in the denominators.
type ScoreReport struct {
	Schema             string   `json:"schema"`
	Sessions           int      `json:"sessions"`
	Reviewed           int      `json:"reviewed"`
	Unreviewed         int      `json:"unreviewed"`
	Decisions          Metric   `json:"decisions"`
	Links              Metric   `json:"links"`
	UnreviewedSessions []string `json:"unreviewed_sessions"`
	Notes              []string `json:"notes,omitempty"`
}

// Metric is the JSON form of a recall count. Recall and precision are
// null when the denominator is zero.
type Metric struct {
	Labeled   int      `json:"labeled"`
	Recorded  int      `json:"recorded"`
	Hits      int      `json:"hits"`
	Recall    *float64 `json:"recall"`
	Precision *float64 `json:"precision"`
	Wilson95  *wilson  `json:"wilson95"`
}

type wilson struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// Score compares reviewed labels with the snapshot stored on the review
// file. It does not read a store and it does not call a model.
func Score(f File) (ScoreReport, error) {
	rep := ScoreReport{
		Schema:             SchemaReviewed,
		Sessions:           len(f.Sessions),
		UnreviewedSessions: []string{},
	}
	var decL, decR, decH, linkL, linkR, linkH int
	for _, sess := range f.Sessions {
		ready, note, err := sessionReady(sess)
		if err != nil {
			return ScoreReport{}, err
		}
		if !ready {
			rep.Unreviewed++
			rep.UnreviewedSessions = append(rep.UnreviewedSessions, sess.SessionID)
			if note != "" {
				rep.Notes = append(rep.Notes, note)
			}
			continue
		}
		labels, err := groundTruth(sess)
		if err != nil {
			return ScoreReport{}, err
		}
		sc := recall.Score(recall.Fixture{Name: "session", Labels: labels}, graphOf(sess))
		rep.Reviewed++
		decL += sc.Decisions.Labeled
		decR += sc.Decisions.Recorded
		decH += sc.Decisions.Hits
		linkL += sc.Links.Labeled
		linkR += sc.Links.Recorded
		linkH += sc.Links.Hits
	}
	rep.Decisions = metricJSON(recall.NewMetric(decL, decR, decH))
	rep.Links = metricJSON(recall.NewMetric(linkL, linkR, linkH))
	return rep, nil
}

// JSON is the indented score.
func (r ScoreReport) JSON() (string, error) {
	body, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	return string(body) + "\n", nil
}

// Markdown is the human-readable score.
func (r ScoreReport) Markdown() string {
	var b strings.Builder
	b.WriteString("# Reviewed decision recall\n\n")
	fmt.Fprintf(&b, "Sessions %d. Reviewed %d. Unreviewed %d. Unreviewed sessions are not in the denominators.\n\n", r.Sessions, r.Reviewed, r.Unreviewed)
	b.WriteString("| | Labeled | Recorded | Hits | Recall | Precision | Wilson 95% |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	writeMetric(&b, "Decisions", r.Decisions)
	writeMetric(&b, "Commit links", r.Links)
	b.WriteString("\n")
	for _, id := range r.UnreviewedSessions {
		fmt.Fprintf(&b, "- unreviewed `%s`\n", id)
	}
	for _, note := range r.Notes {
		fmt.Fprintf(&b, "- %s\n", note)
	}
	if len(r.UnreviewedSessions) > 0 || len(r.Notes) > 0 {
		b.WriteString("\n")
	}
	return b.String()
}

func writeMetric(b *strings.Builder, name string, m Metric) {
	recall, prec, wil := "undefined", "undefined", "undefined"
	if m.Recall != nil {
		recall = fmt.Sprintf("%.6f", *m.Recall)
	}
	if m.Precision != nil {
		prec = fmt.Sprintf("%.6f", *m.Precision)
	}
	if m.Wilson95 != nil {
		wil = fmt.Sprintf("[%.6f, %.6f]", m.Wilson95.Low, m.Wilson95.High)
	}
	fmt.Fprintf(b, "| %s | %d | %d | %d | %s | %s | %s |\n", name, m.Labeled, m.Recorded, m.Hits, recall, prec, wil)
}

func metricJSON(m recall.Metric) Metric {
	out := Metric{Labeled: m.Labeled, Recorded: m.Recorded, Hits: m.Hits}
	if m.RecallDefined {
		v := m.Recall
		out.Recall = &v
	}
	if m.PrecisionDefined {
		v := m.Precision
		out.Precision = &v
	}
	if m.Wilson95 != nil {
		out.Wilson95 = &wilson{Low: m.Wilson95.Low, High: m.Wilson95.High}
	}
	return out
}

func sessionReady(sess Session) (bool, string, error) {
	if sess.SessionID == "" {
		return false, "", fmt.Errorf("review session id is empty")
	}
	switch sess.Review {
	case "pending":
		return false, "", nil
	case "accept":
	default:
		return false, "", fmt.Errorf("session %s review %q", sess.SessionID, sess.Review)
	}
	for _, item := range sess.Items {
		switch item.Review {
		case "pending":
			return false, fmt.Sprintf("session %s still has a pending label", sess.SessionID), nil
		case "accept", "override", "reject":
		default:
			return false, "", fmt.Errorf("session %s label review %q", sess.SessionID, item.Review)
		}
	}
	return true, "", nil
}

func groundTruth(sess Session) (recall.Labels, error) {
	labels := recall.Labels{Decisions: []recall.LabeledDecision{}, Links: []recall.LabeledLink{}}
	ids := map[string]bool{}
	for _, item := range sess.Added {
		switch item.Kind {
		case "decision", "link":
		default:
			return recall.Labels{}, fmt.Errorf("session %s added kind %q", sess.SessionID, item.Kind)
		}
	}
	addDec := func(l Label) error {
		if err := decision.ValidateRecord(decision.RecordInput{ID: l.ID, Statement: l.Statement, Status: l.Status}); err != nil {
			return fmt.Errorf("session %s: %w", sess.SessionID, err)
		}
		if ids[l.ID] {
			return fmt.Errorf("session %s duplicate decision %s", sess.SessionID, l.ID)
		}
		ids[l.ID] = true
		labels.Decisions = append(labels.Decisions, recall.LabeledDecision{ID: l.ID, Statement: l.Statement, Status: l.Status})
		return nil
	}
	for _, item := range sess.Items {
		if item.Review == "reject" {
			continue
		}
		label, err := chosenLabel(sess.SessionID, item)
		if err != nil {
			return recall.Labels{}, err
		}
		if item.Kind == "decision" {
			if err := addDec(label); err != nil {
				return recall.Labels{}, err
			}
		}
	}
	for _, item := range sess.Added {
		if item.Kind != "decision" {
			continue
		}
		if item.Proposal == nil {
			return recall.Labels{}, fmt.Errorf("session %s added decision is empty", sess.SessionID)
		}
		if err := addDec(*item.Proposal); err != nil {
			return recall.Labels{}, err
		}
	}
	addLink := func(l Label) error {
		if !shaPattern.MatchString(l.Commit) || !contains(sess.Commits, l.Commit) {
			return fmt.Errorf("session %s link commit is not in the session", sess.SessionID)
		}
		if !ids[l.Decision] {
			return fmt.Errorf("session %s link decision %s is not a reviewed decision", sess.SessionID, l.Decision)
		}
		key := l.Commit + " " + l.Decision
		for _, have := range labels.Links {
			if have.Commit+" "+have.Decision == key {
				return fmt.Errorf("session %s duplicate link %s", sess.SessionID, key)
			}
		}
		labels.Links = append(labels.Links, recall.LabeledLink{Commit: l.Commit, Decision: l.Decision})
		return nil
	}
	for _, item := range sess.Items {
		if item.Kind != "link" || item.Review == "reject" {
			continue
		}
		label, err := chosenLabel(sess.SessionID, item)
		if err != nil {
			return recall.Labels{}, err
		}
		if err := addLink(label); err != nil {
			return recall.Labels{}, err
		}
	}
	for _, item := range sess.Added {
		if item.Kind != "link" {
			continue
		}
		if item.Proposal == nil {
			return recall.Labels{}, fmt.Errorf("session %s added link is empty", sess.SessionID)
		}
		if err := addLink(*item.Proposal); err != nil {
			return recall.Labels{}, err
		}
	}
	return labels, nil
}

func chosenLabel(session string, item Item) (Label, error) {
	switch item.Review {
	case "accept":
		if item.Proposal == nil {
			return Label{}, fmt.Errorf("session %s accepted label is empty", session)
		}
		return *item.Proposal, nil
	case "override":
		if item.Override == nil {
			return Label{}, fmt.Errorf("session %s override is empty", session)
		}
		return *item.Override, nil
	default:
		return Label{}, fmt.Errorf("session %s label review %q", session, item.Review)
	}
}

func graphOf(sess Session) decision.Graph {
	g := decision.Graph{}
	for _, d := range sess.Recorded.Decisions {
		g.Decisions = append(g.Decisions, decision.Record{ID: d.ID, Statement: d.Statement, Status: d.Status})
	}
	for _, l := range sess.Recorded.Links {
		g.Edges = append(g.Edges, decision.Edge{
			Relation: decision.RelImplements,
			From:     decision.Endpoint{Kind: decision.KindCommit, Ref: l.Commit},
			To:       decision.Endpoint{Kind: decision.KindDecision, Ref: l.Decision},
		})
	}
	return g
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
