// Package summary turns collected telemetry into one block per session.
//
// Claude Code, Codex, Qwen Code, Grok Build, and Pi do not emit the same signals. Every
// number names the signal it came from. A signal that did not arrive is
// listed as missing, with the reason when the telemetry itself explains it.
package summary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/paulpham157/sdf/internal/pricing"
)

// ToolCall is one tool invocation joined from a span and, when present, a log.
type ToolCall struct {
	Name            *string  `json:"name"`
	CallID          *string  `json:"call_id"`
	Success         *string  `json:"success"`
	DurationMS      *float64 `json:"duration_ms"`
	Count           *float64 `json:"count"`
	Source          string   `json:"source"`
	WaitMS          *float64 `json:"wait_ms"`
	WaitSource      *string  `json:"wait_source"`
	ExecutionMS     *float64 `json:"execution_ms"`
	ExecutionSource *string  `json:"execution_source"`
	FilePath        *string  `json:"file_path,omitempty"`
	FullCommand     *string  `json:"full_command,omitempty"`
	ToolOutput      *string  `json:"tool_output,omitempty"`
}

// SpanNode is one node of the printed span tree.
type SpanNode struct {
	Name            string     `json:"name"`
	DurationMS      *float64   `json:"duration_ms"`
	CallID          *string    `json:"call_id"`
	ToolName        *string    `json:"tool_name"`
	Success         *string    `json:"success"`
	SuccessSource   *string    `json:"success_source"`
	WaitMS          *float64   `json:"wait_ms"`
	WaitSource      *string    `json:"wait_source"`
	ExecutionMS     *float64   `json:"execution_ms"`
	ExecutionSource *string    `json:"execution_source"`
	StatusCode      string     `json:"status_code"`
	StatusMessage   *string    `json:"status_message"`
	ErrorType       *string    `json:"error_type"` // error.type, error_type, or exception.type
	Children        []SpanNode `json:"children"`
	// FlattenedDescendants is set only on a node at MaxSpanDepth: its
	// Children are then all of its descendants as leaves, depth-first, and
	// this is how many there are. It is omitted for every other node.
	FlattenedDescendants int `json:"flattened_descendants,omitempty"`
}

// LogLine is a collapsed log event.
type LogLine struct {
	Name   string  `json:"name"`
	Count  int     `json:"count"`
	Detail *string `json:"detail"`
}

// MetricLine is one reduced metric point.
type MetricLine struct {
	Name   string  `json:"name"`
	Value  float64 `json:"value"`
	Unit   *string `json:"unit"`
	Detail *string `json:"detail"`
	Source string  `json:"source"`
}

// Missing explains a signal that did not arrive.
type Missing struct {
	Signal string `json:"signal"`
	Reason string `json:"reason"`
}

// SessionSummary is one real session.
type SessionSummary struct {
	SessionID               string        `json:"session_id"`
	Tool                    string        `json:"tool"`
	ServiceNames            []string      `json:"service_names"`
	Models                  []string      `json:"models"`
	Traces                  int           `json:"traces"`
	Logs                    int           `json:"logs"`
	Metrics                 int           `json:"metrics"`
	DurationMS              *float64      `json:"duration_ms"`
	DurationSource          *string       `json:"duration_source"`
	Tokens                  OrderedFloats `json:"tokens"`
	TokensSource            *string       `json:"tokens_source"`
	TokensMethod            *string       `json:"tokens_method"`
	CostUSD                 *float64      `json:"cost_usd"`
	CostSource              *string       `json:"cost_source"`
	CostNote                *string       `json:"cost_note"`
	AgentReportedCostUSD    *float64      `json:"agent_reported_cost_usd"`
	AgentReportedCostSource *string       `json:"agent_reported_cost_source"`
	AgentReportedCostNote   *string       `json:"agent_reported_cost_note"`
	// ComputedCost is SDF's price for the summarized token counts.
	// A nil USD inside it means the price is unknown, not zero.
	ComputedCost *pricing.Cost   `json:"computed_cost_usd"`
	Spans        []SpanNode      `json:"spans"`
	SpansHidden  int             `json:"spans_hidden"`
	LogEvents    []LogLine       `json:"log_events"`
	MetricLines  []MetricLine    `json:"metric_lines"`
	Missing      []Missing       `json:"missing"`
	ToolCalls    []ToolCall      `json:"tool_calls"`
	Reasoning    []string        `json:"reasoning,omitempty"`
	Repository   RepositoryFacts `json:"repository"`
	Outcome      *SessionOutcome `json:"outcome,omitempty"`
}

// RepositoryFacts is what the agent exported about where the session ran.
// Paths and commit ids come only from those attributes.
type RepositoryFacts struct {
	WorkDirs            []string     `json:"work_dirs"`
	CommitSHAs          []string     `json:"commit_shas"`
	RepositoryURL       string       `json:"repository_url,omitempty"`
	Owner               string       `json:"owner,omitempty"`
	RepositoryName      string       `json:"repository_name,omitempty"`
	Provider            string       `json:"provider,omitempty"`
	AmbiguousWorkDirs   bool         `json:"ambiguous_work_dirs,omitempty"`
	AmbiguousRepository bool         `json:"ambiguous_repository,omitempty"`
	StartUnixNano       *int64       `json:"start_unix_nano,omitempty"`
	EndUnixNano         *int64       `json:"end_unix_nano,omitempty"`
	HookCommits         []HookCommit `json:"hook_commits,omitempty"`
}

// HookCommit is one sdf.git.commit event already attributed to this session.
// RewrittenFrom is the previous SHA when post-rewrite reported a replacement.
// Branch is sdf.git.branch. Detached HEAD is not stored.
type HookCommit struct {
	SHA           string `json:"sha"`
	Repo          string `json:"repo,omitempty"`
	Branch        string `json:"branch,omitempty"`
	RewrittenFrom string `json:"rewritten_from,omitempty"`
}

// SessionOutcome is the git result attached to one session.
// Match is "exact", "hook", "trailer", or "heuristic" when Status is "linked".
// exact is a SHA the agent exported. hook is an sdf git hook event for this
// session. trailer is an SDF-Session line in a commit message. heuristic is
// the single-commit time window. The order is exact, hook, trailer, heuristic.
// Accepted is nil when merge status was not established. hook and trailer are
// attributions, not guesses.
type SessionOutcome struct {
	Status         string         `json:"status"`
	Match          string         `json:"match,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	Repo           string         `json:"repo,omitempty"`
	Commits        []LinkedCommit `json:"commits,omitempty"`
	PullRequest    *PullRequest   `json:"pull_request,omitempty"`
	CI             string         `json:"ci,omitempty"`
	Accepted       *bool          `json:"accepted"`
	AcceptedReason string         `json:"accepted_reason,omitempty"`
}

// LinkedCommit is one commit the linker attached to a session.
type LinkedCommit struct {
	SHA           string `json:"sha"`
	Subject       string `json:"subject,omitempty"`
	CommitterUnix int64  `json:"committer_unix,omitempty"`
}

// PullRequest is a GitHub pull request that contains the linked commits.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url,omitempty"`
	State  string `json:"state,omitempty"`
	Merged bool   `json:"merged"`
}

// Budget is one ceiling in USD over one window.
// Window is "store" for every session, or "day" for one calendar day.
// CeilingUSD is a decimal string. Day is UTC when Window is "day".
type Budget struct {
	CeilingUSD string
	Window     string
	Day        time.Time
}

// BudgetStatus is computed session cost compared with one local ceiling.
// Status is "within", "over", or "unknown".
// TotalUSD is empty when Status is "unknown": an unknown cost is not summed.
// UnknownCost counts sessions whose computed cost is nil or not known.
type BudgetStatus struct {
	Status      string `json:"status"`
	TotalUSD    string `json:"total_usd,omitempty"`
	CeilingUSD  string `json:"ceiling_usd"`
	Window      string `json:"window"`
	Day         string `json:"day,omitempty"`
	Sessions    int    `json:"sessions"`
	UnknownCost int    `json:"unknown_cost"`
	Reason      string `json:"reason,omitempty"`
}

// MergedSessionCost is the computed cost of sessions whose linked pull
// request merged, divided by how many such sessions there are.
// Policy is "merged_pr": a session counts when that pull request is merged.
// It is set whenever the value is produced.
//
// Status "known" means every merged session has a known cost. USD is that
// quotient (the same number as before this field was renamed).
// MergedSessions is the count and MergedCostUSD is the sum.
// Status "partial" means at least one merged session has an unknown cost,
// every outcome is known, and the same commit is not linked twice. USD is
// empty, PartialUSD is the sum of the known costs, and UnknownCount is how
// many merged sessions have no price.
// Status "none" means sessions exist and every outcome is known, but nothing
// merged. The reason is "no merged sessions". Nothing is divided by zero.
// Status "unknown" is everything else: no sessions, an unknown outcome, a
// duplicate commit, or a non-decimal cost. USD is empty unless Status is
// "known". This number is not checked against a verdict. CPAO is the
// figure that is.
type MergedSessionCost struct {
	Status         string `json:"status"`
	USD            string `json:"usd,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Note           string `json:"note,omitempty"`
	Policy         string `json:"policy"`
	MergedSessions int    `json:"merged_sessions,omitempty"`
	MergedCostUSD  string `json:"merged_cost_usd,omitempty"`
	PartialUSD     string `json:"partial_usd,omitempty"`
	UnknownCount   int    `json:"unknown_count"`
	Sessions       int    `json:"sessions"`
	UnknownCost    int    `json:"unknown_cost"`
	UnknownOutcome int    `json:"unknown_outcome"`
}

// CPAO is computed cost divided by the number of unique accepted outcomes.
// An outcome is one task and one git tree, and it is counted only when at
// least one input session is linked to a pull request for it. Policy is
// "github_merge_tree": a merged pull request counts when its tree equals a
// PASS verdict's tree, that verdict's task_id is the pull request's own,
// and no FAIL verdict names that same task and tree. The merge SHA is not
// compared with submitted_sha. A tree that does not match is not counted.
// Two pull requests with the same tree do not share one verdict. Pull
// request identity is the repository plus the number. The same number in
// two repositories is two pull requests.
//
// Status "known" means every session on an accepted outcome has a known
// cost. USD is the quotient. Outcomes is the unique count and CostUSD is
// the sum.
// Status "partial" means at least one of those sessions has an unknown
// cost. USD is empty, PartialUSD is the sum of the known costs,
// UnknownCount is how many of those sessions have no price, and Outcomes
// is still the unique count. Nothing is divided.
// Status "none" means sessions exist and no outcome in this input was
// accepted. The reason is "no accepted outcomes" when evidence was
// supplied, and "no acceptance evidence supplied" when it was not.
// Nothing is divided by zero.
// Status "unknown" is no sessions, a cost that is not a decimal, or one
// repository's pull request number listed twice. USD is empty unless
// Status is "known".
type CPAO struct {
	Status       string `json:"status"`
	USD          string `json:"usd,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Note         string `json:"note,omitempty"`
	Policy       string `json:"policy"`
	Outcomes     int    `json:"outcomes,omitempty"`
	CostUSD      string `json:"cost_usd,omitempty"`
	PartialUSD   string `json:"partial_usd,omitempty"`
	UnknownCount int    `json:"unknown_count"`
	Sessions     int    `json:"sessions"`
}

// Unattributed is records that could not be joined to exactly one session.
type Unattributed struct {
	Tool    string   `json:"tool"`
	Traces  int      `json:"traces"`
	Logs    int      `json:"logs"`
	Metrics int      `json:"metrics"`
	Names   []string `json:"names"`
	Reason  string   `json:"reason"`
}

// Report is the full summary.
type Report struct {
	Sessions          []SessionSummary   `json:"sessions"`
	Unattributed      []Unattributed     `json:"unattributed"`
	MergedSessionCost *MergedSessionCost `json:"merged_session_cost,omitempty"`
	// CPAO is cost per accepted outcome. Nil means it was not computed.
	// outcome.Attach always sets it.
	CPAO *CPAO `json:"cpao,omitempty"`
	// Budget is set only when a budget file was passed in. Nil leaves the
	// report identical to a report with no budget configured.
	Budget *BudgetStatus `json:"budget,omitempty"`
	// PathWarnings names a repo and a path written by two sessions inside
	// one hour. Empty leaves the report identical to a report with none.
	PathWarnings []PathWarning `json:"path_warnings,omitempty"`
}

// PathWarning is one path two sessions wrote in overlapping time.
type PathWarning struct {
	Repo       string   `json:"repo"`
	Path       string   `json:"path"`
	SessionIDs []string `json:"session_ids"`
}

// OrderedFloats is a JSON object that keeps insertion order. Python dicts
// do; encoding/json sorts map keys.
type OrderedFloats struct {
	Keys []string
	Vals map[string]float64
}

// Add sums v into key, appending key the first time it is seen.
func (o *OrderedFloats) Add(key string, v float64) {
	o.ensure()
	if _, ok := o.Vals[key]; !ok {
		o.Keys = append(o.Keys, key)
	}
	o.Vals[key] += v
}

// Set stores v at key, appending key the first time it is seen.
func (o *OrderedFloats) Set(key string, v float64) {
	o.ensure()
	if _, ok := o.Vals[key]; !ok {
		o.Keys = append(o.Keys, key)
	}
	o.Vals[key] = v
}

// Get returns the value stored at key.
func (o OrderedFloats) Get(key string) (float64, bool) {
	if o.Vals == nil {
		return 0, false
	}
	v, ok := o.Vals[key]
	return v, ok
}

// Len is the number of keys.
func (o OrderedFloats) Len() int { return len(o.Keys) }

func (o *OrderedFloats) ensure() {
	if o.Vals == nil {
		o.Vals = map[string]float64{}
	}
}

// UnmarshalJSON reads an object and keeps the key order from the payload.
func (o *OrderedFloats) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*o = OrderedFloats{}
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return fmt.Errorf("tokens: expected an object")
	}
	o.Keys = nil
	o.Vals = map[string]float64{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			return fmt.Errorf("tokens: expected a string key")
		}
		var value float64
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if _, exists := o.Vals[key]; !exists {
			o.Keys = append(o.Keys, key)
		}
		o.Vals[key] = value
	}
	end, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := end.(json.Delim); !ok || delim != '}' {
		return fmt.Errorf("tokens: expected the end of the object")
	}
	return nil
}

// MarshalJSON writes an object in insertion order. An empty value is {}.
func (o OrderedFloats) MarshalJSON() ([]byte, error) {
	if len(o.Keys) == 0 {
		return []byte("{}"), nil
	}
	buf := []byte{'{'}
	for i, key := range o.Keys {
		if i > 0 {
			buf = append(buf, ',')
		}
		kb, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		vb, err := json.Marshal(o.Vals[key])
		if err != nil {
			return nil, err
		}
		buf = append(buf, kb...)
		buf = append(buf, ':')
		buf = append(buf, vb...)
	}
	buf = append(buf, '}')
	return buf, nil
}
