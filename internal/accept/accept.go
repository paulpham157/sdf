// Package accept computes cost per accepted outcome (CPAO).
//
// An accepted outcome is one task and one git tree. CPAO is the computed
// cost of the sessions that contributed to accepted outcomes, divided by
// how many distinct outcomes there are. It does not divide by the number
// of sessions. merged_session_cost stays a separate figure.
//
// Policy github_merge_tree: a GitHub merge is acceptance only when the
// merged tree equals the tree on a PASS verdict and that verdict's task_id
// is the pull request's own task_id. The merge commit SHA is not compared
// with submitted_sha. A squash or rebase whose tree does not match is left
// out. Two pull requests that share a tree do not share a verdict: only the
// pull request whose own task_id is on that PASS verdict is counted.
package accept

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/paulpham157/sdf/internal/summary"
)

// PolicyName is the acceptance policy recorded on a CPAO value.
// A pull request counts when it is merged and a PASS verdict carries that
// pull request's task_id and the same git tree. submitted_sha is not the
// match key.
const PolicyName = "github_merge_tree"

// Evidence is the set of pull requests and verdicts CPAO matches.
// An empty or nil Evidence accepts nothing.
type Evidence struct {
	Pulls    []Pull
	Verdicts []Verdict
}

// Pull is one GitHub pull request. Tree is the tree of the merge result
// (the merge commit's tree), not the merge commit SHA. MergeSHA is recorded
// so a caller can show that a squash's new SHA still counts when Tree
// matches. Cost does not read MergeSHA.
type Pull struct {
	Number   int
	Merged   bool
	TaskID   string
	Tree     string
	MergeSHA string
}

// Verdict is one verifier result. Tree, SubmittedSHA, TaskID, and Status
// are the fields a PASS verdict carries. SubmittedSHA is not the match key.
// Cost does not read SubmittedSHA.
type Verdict struct {
	TaskID       string
	Tree         string
	SubmittedSHA string
	Status       string
}

// Session is one session's contribution. Pull is the pull request number
// the session is linked to. Zero means it is not linked to one. CostUSD
// empty means the computed cost is unknown.
type Session struct {
	ID      string
	Pull    int
	CostUSD string
}

// Input is everything Cost reads. Sessions that do not name an accepted
// pull request contribute neither cost nor an outcome.
type Input struct {
	Sessions []Session
	Pulls    []Pull
	Verdicts []Verdict
}

// ForSessions builds CPAO for summary sessions. ev nil accepts nothing,
// which is status none when sessions exist and unknown when they do not.
func ForSessions(sessions []summary.SessionSummary, ev *Evidence) summary.CPAO {
	in := Input{Sessions: SessionsFrom(sessions)}
	if ev != nil {
		in.Pulls = ev.Pulls
		in.Verdicts = ev.Verdicts
	}
	return Cost(in)
}

// SessionsFrom copies the pull request number and the known computed cost
// off each session. A session with no pull request, or a cost that is not
// known, stays in the list so the session count is unchanged.
func SessionsFrom(sessions []summary.SessionSummary) []Session {
	out := make([]Session, len(sessions))
	for i, session := range sessions {
		item := Session{ID: session.SessionID}
		if session.Outcome != nil && session.Outcome.PullRequest != nil && session.Outcome.PullRequest.Number > 0 {
			item.Pull = session.Outcome.PullRequest.Number
		}
		if usd, ok := summary.KnownComputedUSD(session.ComputedCost); ok {
			item.CostUSD = usd
		}
		out[i] = item
	}
	return out
}

// Cost divides contributing computed cost by the number of unique accepted
// outcomes. The quotient is produced only when that count is greater than
// zero and every contributing cost is a known decimal. Status none and
// status partial leave USD empty.
func Cost(in Input) summary.CPAO {
	out := summary.CPAO{
		Status:   "unknown",
		Policy:   PolicyName,
		Sessions: len(in.Sessions),
	}
	if len(in.Sessions) == 0 {
		out.Reason = "no sessions"
		return out
	}
	byPull, outcomes, dup := acceptedPulls(in.Pulls, in.Verdicts)
	if dup > 0 {
		out.Reason = fmt.Sprintf("pull request %d is listed more than once", dup)
		return out
	}
	// No match is an empty denominator. Return before any division.
	if len(outcomes) == 0 {
		out.Status = "none"
		out.Reason = "no accepted outcomes"
		out.USD = ""
		return out
	}
	var sum big.Rat
	unknown := 0
	for _, session := range in.Sessions {
		if _, ok := byPull[session.Pull]; !ok {
			continue
		}
		if session.CostUSD == "" {
			unknown++
			continue
		}
		part, ok := new(big.Rat).SetString(session.CostUSD)
		if !ok || part.Sign() < 0 {
			out.Reason = "session " + session.ID + " has a computed cost that is not a decimal"
			out.UnknownCount = unknown
			return out
		}
		sum.Add(&sum, part)
	}
	n := len(outcomes)
	out.Outcomes = n
	out.UnknownCount = unknown
	if unknown > 0 {
		total, ok := decimalString(&sum)
		if !ok {
			out.Reason = "accepted cost is not a terminating decimal"
			out.USD = ""
			return out
		}
		out.Status = "partial"
		out.USD = ""
		out.PartialUSD = total
		out.Reason = acceptedUnknownReason(unknown)
		return out
	}
	total, ok := decimalString(&sum)
	if !ok {
		out.Reason = "accepted cost is not a terminating decimal"
		out.USD = ""
		return out
	}
	each := new(big.Rat).Quo(&sum, big.NewRat(int64(n), 1))
	text, exact := decimalString(each)
	if !exact {
		text = roundDecimal(each, 12)
		out.Note = "ratio rounded to 12 decimal places"
	}
	out.Status = "known"
	out.USD = text
	out.CostUSD = total
	out.Reason = ""
	return out
}

// acceptedPulls returns the accepted pull request numbers and the distinct
// outcome keys. A pull request is accepted when it is merged and some
// verdict has status PASS, the same task_id, and the same tree. Matching
// is fail-closed: an empty task id, a tree that is not a git object id, a
// verdict that is not PASS, or a tree that only matches a different task
// is not a match. dup is a pull request number listed more than once, or
// zero.
func acceptedPulls(pulls []Pull, verdicts []Verdict) (map[int]string, map[string]struct{}, int) {
	pass := map[string]struct{}{}
	for _, verdict := range verdicts {
		if verdict.Status != "PASS" {
			continue
		}
		task, ok := taskID(verdict.TaskID)
		if !ok {
			continue
		}
		tree, ok := treeOID(verdict.Tree)
		if !ok {
			continue
		}
		pass[outcomeKey(task, tree)] = struct{}{}
	}
	counts := map[int]int{}
	for _, pull := range pulls {
		if pull.Number <= 0 {
			continue
		}
		counts[pull.Number]++
	}
	for number, n := range counts {
		if n > 1 {
			return nil, nil, number
		}
	}
	byPull := map[int]string{}
	outcomes := map[string]struct{}{}
	for _, pull := range pulls {
		if !pull.Merged || pull.Number <= 0 {
			continue
		}
		task, ok := taskID(pull.TaskID)
		if !ok {
			continue
		}
		tree, ok := treeOID(pull.Tree)
		if !ok {
			continue
		}
		key := outcomeKey(task, tree)
		if _, ok := pass[key]; !ok {
			continue
		}
		byPull[pull.Number] = key
		outcomes[key] = struct{}{}
	}
	return byPull, outcomes, 0
}

func outcomeKey(task, tree string) string {
	return task + "\x00" + tree
}

func taskID(s string) (string, bool) {
	if s == "" || strings.ContainsRune(s, 0) || strings.ContainsAny(s, "\r\n") {
		return "", false
	}
	return s, true
}

// treeOID accepts a SHA-1 or SHA-256 git tree id. Comparison is case
// insensitive. Anything else, including an empty string, is not an id.
func treeOID(s string) (string, bool) {
	if len(s) != 40 && len(s) != 64 {
		return "", false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return "", false
		}
	}
	return strings.ToLower(s), true
}

func acceptedUnknownReason(n int) string {
	if n == 1 {
		return "1 accepted session has unknown computed cost; partial total only"
	}
	return fmt.Sprintf("%d accepted sessions have unknown computed cost; partial total only", n)
}
