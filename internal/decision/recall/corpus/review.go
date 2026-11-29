package corpus

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// File is the human-review document. A person sets each item's review
// and then sets the session review to accept. Pending sessions are not
// ground truth.
type File struct {
	Schema   string    `json:"schema"`
	Sessions []Session `json:"sessions"`
}

// Session is one exported session plus the proposal and the person's
// review. Review is pending or accept. Recorded and Commits are the
// export snapshot, so scoring does not read the store again.
type Session struct {
	SessionID      string   `json:"session_id"`
	Review         string   `json:"review"`
	ProposalStatus string   `json:"proposal_status"`
	Reason         string   `json:"reason,omitempty"`
	InvalidReason  string   `json:"invalid_reason,omitempty"`
	Items          []Item   `json:"items"`
	Added          []Item   `json:"added"`
	Commits        []string `json:"commits"`
	Recorded       Recorded `json:"recorded"`
}

// Item is one proposed label or one label the person added. Review is
// pending, accept, override, or reject. Added items are stored with
// review accept. Override is the replacement label when review is override.
type Item struct {
	Kind     string `json:"kind"`
	Review   string `json:"review"`
	Proposal *Label `json:"proposal,omitempty"`
	Override *Label `json:"override,omitempty"`
}

// Label is a decision or a commit link. Decision labels use ID,
// Statement, and Status. Link labels use Commit and Decision.
type Label struct {
	ID        string `json:"id,omitempty"`
	Statement string `json:"statement,omitempty"`
	Status    string `json:"status,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Decision  string `json:"decision,omitempty"`
}

// BuildReview turns export cases and proposal results into a review
// file. Every session and every proposed label starts at pending.
// len(results) must equal len(cases).
func BuildReview(cases []SessionCase, results []Result) (File, error) {
	if len(cases) != len(results) {
		return File{}, fmt.Errorf("review has %d sessions and %d proposals", len(cases), len(results))
	}
	f := File{Schema: SchemaReview, Sessions: []Session{}}
	for i, cas := range cases {
		cas.normalize()
		res := results[i]
		sess := Session{
			SessionID: cas.SessionID,
			Review:    "pending",
			Items:     []Item{},
			Added:     []Item{},
			Commits:   append([]string{}, cas.Commits...),
			Recorded:  cas.Recorded,
		}
		switch {
		case res.Invalid:
			sess.ProposalStatus = "invalid"
			sess.InvalidReason = res.InvalidReason
		case res.Proposal.Abstain:
			sess.ProposalStatus = "abstain"
			sess.Reason = res.Proposal.Reason
		default:
			sess.ProposalStatus = "proposed"
			sess.Reason = res.Proposal.Reason
			for _, d := range res.Proposal.Decisions {
				label := Label{ID: d.ID, Statement: d.Statement, Status: d.Status}
				sess.Items = append(sess.Items, Item{Kind: "decision", Review: "pending", Proposal: &label})
			}
			for _, l := range res.Proposal.Links {
				label := Label{Commit: l.Commit, Decision: l.Decision}
				sess.Items = append(sess.Items, Item{Kind: "link", Review: "pending", Proposal: &label})
			}
		}
		f.Sessions = append(f.Sessions, sess)
	}
	return f, nil
}

// WriteReview writes path at mode 0600. The file contains proposed
// statements, which are session text when the export included content.
func WriteReview(path string, f File) error {
	if f.Schema == "" {
		f.Schema = SchemaReview
	}
	if f.Sessions == nil {
		f.Sessions = []Session{}
	}
	body, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, append(body, '\n'))
}

// ReadReview parses a review file. Unknown fields are rejected.
func ReadReview(body []byte) (File, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(body)))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return File{}, err
	}
	if dec.More() {
		return File{}, fmt.Errorf("review file has trailing JSON")
	}
	if f.Schema != SchemaReview {
		return File{}, fmt.Errorf("review schema %q", f.Schema)
	}
	if f.Sessions == nil {
		f.Sessions = []Session{}
	}
	for i := range f.Sessions {
		if f.Sessions[i].Items == nil {
			f.Sessions[i].Items = []Item{}
		}
		if f.Sessions[i].Added == nil {
			f.Sessions[i].Added = []Item{}
		}
		if f.Sessions[i].Commits == nil {
			f.Sessions[i].Commits = []string{}
		}
		if f.Sessions[i].Recorded.Decisions == nil {
			f.Sessions[i].Recorded.Decisions = []Decision{}
		}
		if f.Sessions[i].Recorded.Links == nil {
			f.Sessions[i].Recorded.Links = []Link{}
		}
	}
	return f, nil
}

// ReadReviewFile reads path.
func ReadReviewFile(path string) (File, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return File{}, err
	}
	f, err := ReadReview(body)
	if err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}
