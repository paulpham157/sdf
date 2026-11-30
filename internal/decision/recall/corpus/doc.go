// Package corpus exports real sessions for a person to label.
//
// Export reads a local store and writes judge cases. Bodies are omitted
// unless the caller sets Content. Propose asks the LLM judge for labels.
// The review file is what a person accepts or overrides. Score compares
// those reviewed labels with the decisions and commit links the export
// snapshotted. This package does not commit session text, and its tests
// use synthetic stores only.
package corpus

import (
	"regexp"
	"strings"
)

const (
	// SchemaSession is one exported session.
	SchemaSession = "sdf.decision.recall.session/v1"
	// SchemaSessions is the directory manifest.
	SchemaSessions = "sdf.decision.recall.sessions/v1"
	// SchemaReview is the human-review file.
	SchemaReview = "sdf.decision.recall.review/v1"
	// SchemaReviewed is the score against reviewed labels.
	SchemaReviewed = "sdf.decision.recall.reviewed/v1"

	// DefaultLimit is how many recent sessions Export keeps.
	DefaultLimit = 50
	// MaxLimit is the largest Export limit.
	MaxLimit = 200

	// PromptVersion is the proposal rubric id. The cache hashes the
	// prompt text as well, so an edited prompt misses.
	PromptVersion = "propose-rubric-v1"

	maxTurns     = 40
	maxBodyRunes = 2000
	maxReason    = 400
)

var (
	tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	shaPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	bearerRE     = regexp.MustCompile(`(?i)Bearer\s+\S+`)
	skRE         = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`)
)

// SessionCase is one session prepared for the proposal judge. Recorded
// is the stored graph, not ground truth. Turns omit bodies unless the
// export included content.
type SessionCase struct {
	Schema    string   `json:"schema"`
	SessionID string   `json:"session_id"`
	Content   bool     `json:"content"`
	Latest    string   `json:"latest,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Turns     []Turn   `json:"turns"`
	Commits   []string `json:"commits"`
	Recorded  Recorded `json:"recorded"`
}

// Turn is one log in the session. Body is empty when the export omitted
// content, and it is shortened to maxBodyRunes when it was longer.
type Turn struct {
	Time string `json:"time,omitempty"`
	Name string `json:"name,omitempty"`
	Role string `json:"role,omitempty"`
	Body string `json:"body,omitempty"`
}

// Recorded is the decisions and commit implements links associated with
// the session at export time.
type Recorded struct {
	Decisions []Decision `json:"decisions"`
	Links     []Link     `json:"links"`
}

// Decision is a stored or proposed decision, without provenance.
type Decision struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Status    string `json:"status"`
}

// Link is an implements edge from a commit SHA to a decision id.
type Link struct {
	Commit   string `json:"commit"`
	Decision string `json:"decision"`
}

func (c *SessionCase) normalize() {
	if c.Turns == nil {
		c.Turns = []Turn{}
	}
	if c.Commits == nil {
		c.Commits = []string{}
	}
	if c.Recorded.Decisions == nil {
		c.Recorded.Decisions = []Decision{}
	}
	if c.Recorded.Links == nil {
		c.Recorded.Links = []Link{}
	}
}

// scrubText replaces bearer tokens and sk- tokens. It is not a general
// secret scanner. Other session text can remain when content is included.
func scrubText(s string) string {
	s = bearerRE.ReplaceAllString(s, "Bearer [redacted]")
	s = skRE.ReplaceAllString(s, "[redacted]")
	return s
}

func oneLine(s string, limit int) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return false
	}
	return len([]rune(s)) <= limit
}

func trimRunes(s string, n int) (string, bool) {
	r := []rune(s)
	if len(r) <= n {
		return s, false
	}
	return string(r[:n]), true
}
