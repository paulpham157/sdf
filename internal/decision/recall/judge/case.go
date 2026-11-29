package judge

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall"
)

const maxCaseBytes = 256 * 1024

// Case is one judged example. Labels are ground truth. Recorded is the
// graph the pipeline stored. Deterministic is the exact matcher, and it
// is not rewritten by the verdict.
type Case struct {
	Scenario      string        `json:"scenario"`
	Labels        recall.Labels `json:"labels"`
	Recorded      Recorded      `json:"recorded"`
	Deterministic Deterministic `json:"deterministic"`
}

// Recorded is the stored decisions and commit implements links.
type Recorded struct {
	Decisions []RecordedDecision `json:"decisions"`
	Links     []RecordedLink     `json:"links"`
}

// RecordedDecision is one stored decision, without provenance fields.
type RecordedDecision struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Status    string `json:"status"`
}

// RecordedLink is an implements edge from a commit SHA to a stored
// decision id.
type RecordedLink struct {
	Commit   string `json:"commit"`
	Decision string `json:"decision"`
}

// Deterministic is the exact matcher's pairs and leftovers. Link texts
// are "commit:SHA decision:ID".
type Deterministic struct {
	MatchedDecisions []recall.IDPair `json:"matched_decisions"`
	MissedDecisions  []string        `json:"missed_decisions"`
	FalseDecisions   []string        `json:"false_decisions"`
	MissedLinks      []string        `json:"missed_links"`
	FalseLinks       []string        `json:"false_links"`
}

// FromGraph builds a case from a fixture, the stored graph, and Score.
func FromGraph(fx recall.Fixture, g decision.Graph, det recall.ScenarioResult) (Case, error) {
	rec := Recorded{Decisions: []RecordedDecision{}, Links: []RecordedLink{}}
	seenDec := map[string]bool{}
	for _, d := range g.Decisions {
		if d.ID == "" || seenDec[d.ID] {
			continue
		}
		seenDec[d.ID] = true
		rec.Decisions = append(rec.Decisions, RecordedDecision{
			ID: d.ID, Statement: d.Statement, Status: d.Status,
		})
	}
	seenLink := map[string]bool{}
	for _, e := range g.Edges {
		if e.Relation != decision.RelImplements || e.From.Kind != decision.KindCommit || e.To.Kind != decision.KindDecision {
			continue
		}
		link := RecordedLink{Commit: strings.ToLower(e.From.Ref), Decision: e.To.Ref}
		key := link.Commit + " " + link.Decision
		if seenLink[key] {
			continue
		}
		seenLink[key] = true
		rec.Links = append(rec.Links, link)
	}
	c := Case{
		Scenario: fx.Name,
		Labels:   fx.Labels,
		Recorded: rec,
		Deterministic: Deterministic{
			MatchedDecisions: det.Matched,
			MissedDecisions:  det.MissedDecisions,
			FalseDecisions:   det.FalseDecisions,
			MissedLinks:      det.MissedLinks,
			FalseLinks:       det.FalseLinks,
		},
	}
	c.normalize()
	if err := c.Check(); err != nil {
		return Case{}, err
	}
	return c, nil
}

func (c *Case) normalize() {
	if c.Labels.Decisions == nil {
		c.Labels.Decisions = []recall.LabeledDecision{}
	}
	if c.Labels.Links == nil {
		c.Labels.Links = []recall.LabeledLink{}
	}
	if c.Recorded.Decisions == nil {
		c.Recorded.Decisions = []RecordedDecision{}
	}
	if c.Recorded.Links == nil {
		c.Recorded.Links = []RecordedLink{}
	}
	if c.Deterministic.MatchedDecisions == nil {
		c.Deterministic.MatchedDecisions = []recall.IDPair{}
	}
	if c.Deterministic.MissedDecisions == nil {
		c.Deterministic.MissedDecisions = []string{}
	}
	if c.Deterministic.FalseDecisions == nil {
		c.Deterministic.FalseDecisions = []string{}
	}
	if c.Deterministic.MissedLinks == nil {
		c.Deterministic.MissedLinks = []string{}
	}
	if c.Deterministic.FalseLinks == nil {
		c.Deterministic.FalseLinks = []string{}
	}
}

// JSON is the canonical user message. Field order follows the struct.
func (c Case) JSON() ([]byte, error) {
	c.normalize()
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	if len(b) > maxCaseBytes {
		return nil, fmt.Errorf("judge case is %d bytes", len(b))
	}
	return b, nil
}

// Check reports a case whose matcher leftovers do not partition the
// labels and the stored decisions. Judge refuses a case that fails.
func (c Case) Check() error {
	if strings.TrimSpace(c.Scenario) == "" || strings.ContainsAny(c.Scenario, "\r\n") {
		return errors.New("case scenario is empty")
	}
	labelIDs := map[string]bool{}
	for _, d := range c.Labels.Decisions {
		if d.ID == "" || labelIDs[d.ID] {
			return errors.New("duplicate or empty label id")
		}
		labelIDs[d.ID] = true
	}
	matched := map[string]string{}
	usedRec := map[string]bool{}
	for _, p := range c.Deterministic.MatchedDecisions {
		if !labelIDs[p.LabelID] {
			return fmt.Errorf("matched label %s is not labeled", p.LabelID)
		}
		if _, ok := matched[p.LabelID]; ok {
			return fmt.Errorf("duplicate matched label %s", p.LabelID)
		}
		if p.RecordedID == "" {
			return errors.New("matched recorded id is empty")
		}
		if usedRec[p.RecordedID] {
			return fmt.Errorf("recorded %s matched twice", p.RecordedID)
		}
		matched[p.LabelID] = p.RecordedID
		usedRec[p.RecordedID] = true
	}
	missed := map[string]bool{}
	for _, id := range c.Deterministic.MissedDecisions {
		if !labelIDs[id] {
			return fmt.Errorf("missed decision %s is not labeled", id)
		}
		if _, ok := matched[id]; ok {
			return fmt.Errorf("decision %s is matched and missed", id)
		}
		if missed[id] {
			return fmt.Errorf("duplicate missed decision %s", id)
		}
		missed[id] = true
	}
	if len(matched)+len(missed) != len(labelIDs) {
		return errors.New("matched and missed decisions do not cover the labels")
	}
	recIDs := map[string]bool{}
	for _, d := range c.Recorded.Decisions {
		if d.ID == "" || recIDs[d.ID] {
			return errors.New("duplicate or empty recorded decision")
		}
		recIDs[d.ID] = true
	}
	for _, id := range matched {
		if !recIDs[id] {
			return fmt.Errorf("matched recorded %s is not recorded", id)
		}
	}
	falseDec := map[string]bool{}
	for _, id := range c.Deterministic.FalseDecisions {
		if !recIDs[id] || falseDec[id] {
			return fmt.Errorf("false decision %s", id)
		}
		falseDec[id] = true
	}
	for id := range recIDs {
		_, isFalse := falseDec[id]
		if usedRec[id] == isFalse {
			return fmt.Errorf("recorded decision %s is not exactly one of matched or false", id)
		}
	}
	labLinks := map[string]bool{}
	for _, l := range c.Labels.Links {
		key := l.Commit + "\x00" + l.Decision
		if labLinks[key] {
			return errors.New("duplicate labeled link")
		}
		if !labelIDs[l.Decision] {
			return fmt.Errorf("labeled link decision %s", l.Decision)
		}
		labLinks[key] = true
	}
	seenMiss := map[string]bool{}
	for _, text := range c.Deterministic.MissedLinks {
		if seenMiss[text] {
			return fmt.Errorf("duplicate missed link %q", text)
		}
		seenMiss[text] = true
		commit, dec, ok := splitLink(text)
		if !ok || !labLinks[commit+"\x00"+dec] {
			return fmt.Errorf("missed link %q", text)
		}
	}
	if len(c.Deterministic.MissedLinks) > len(c.Labels.Links) {
		return errors.New("too many missed links")
	}
	recLinks := map[string]bool{}
	for _, l := range c.Recorded.Links {
		if !recIDs[l.Decision] {
			return fmt.Errorf("recorded link decision %s", l.Decision)
		}
		key := l.Commit + "\x00" + l.Decision
		if recLinks[key] {
			return errors.New("duplicate recorded link")
		}
		recLinks[key] = true
	}
	for _, text := range c.Deterministic.FalseLinks {
		commit, dec, ok := splitLink(text)
		if !ok || !recLinks[commit+"\x00"+dec] {
			return fmt.Errorf("false link %q", text)
		}
	}
	return nil
}

func splitLink(text string) (commit, decisionID string, ok bool) {
	const prefix = "commit:"
	if !strings.HasPrefix(text, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(text, prefix)
	i := strings.Index(rest, " decision:")
	if i <= 0 {
		return "", "", false
	}
	commit = rest[:i]
	decisionID = rest[i+len(" decision:"):]
	if commit == "" || decisionID == "" || strings.ContainsAny(decisionID, "\r\n") {
		return "", "", false
	}
	return commit, decisionID, true
}

func linkText(commit, decisionID string) string {
	return "commit:" + commit + " decision:" + decisionID
}
