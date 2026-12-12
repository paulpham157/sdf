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
// pull request whose own task_id is on that PASS verdict is counted. A FAIL
// verdict for that same task and tree blocks the PASS: the pair is not
// accepted. The denominator counts an accepted outcome only when at least
// one input session is linked to a pull request for it.
package accept

import (
	"fmt"
	"math/big"
	"net/url"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/summary"
)

// PolicyName is the acceptance policy recorded on a CPAO value.
// A pull request counts when it is merged and a PASS verdict carries that
// pull request's task_id and the same git tree, and no FAIL verdict carries
// that same pair. submitted_sha is not the match key.
const PolicyName = "github_merge_tree"

// NoEvidenceReason is the CPAO reason when acceptance evidence was not
// supplied. It is not the reason for a supplied set that accepted nothing.
const NoEvidenceReason = "no acceptance evidence supplied"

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
//
// Repo is the repository identity, matched with Session.Repo. Empty Repo
// is the single unnamed repository and matches only another empty Repo.
// A GitHub pull URL and host/owner/name for the same repository are one
// identity. Number alone is not.
type Pull struct {
	Repo     string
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
// the session is linked to. Zero means it is not linked to one. Repo is
// the same identity as Pull.Repo. CostUSD empty means the computed cost
// is unknown.
type Session struct {
	ID      string
	Repo    string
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

// ForSessions builds CPAO for summary sessions. A nil ev was not supplied:
// when sessions exist the status is none and the reason is NoEvidenceReason,
// and nothing is divided. A non-nil ev that accepts nothing is a different
// result, reason "no accepted outcomes".
func ForSessions(sessions []summary.SessionSummary, ev *Evidence) summary.CPAO {
	if ev == nil {
		return unsupplied(len(sessions))
	}
	in := Input{Sessions: SessionsFrom(sessions), Pulls: ev.Pulls, Verdicts: ev.Verdicts}
	return Cost(in)
}

func unsupplied(n int) summary.CPAO {
	out := summary.CPAO{Status: "unknown", Policy: PolicyName, Sessions: n}
	if n == 0 {
		out.Reason = "no sessions"
		return out
	}
	out.Status = "none"
	out.Reason = NoEvidenceReason
	out.USD = ""
	return out
}

// SessionsFrom copies the pull request identity and the known computed cost
// off each session. The identity is the pull request URL's repository plus
// its number. A missing URL leaves Repo empty, which matches only an
// evidence pull whose Repo is also empty. A session with no pull request,
// or a cost that is not known, stays in the list so the session count is
// unchanged.
func SessionsFrom(sessions []summary.SessionSummary) []Session {
	out := make([]Session, len(sessions))
	for i, session := range sessions {
		item := Session{ID: session.SessionID}
		if session.Outcome != nil && session.Outcome.PullRequest != nil && session.Outcome.PullRequest.Number > 0 {
			item.Pull = session.Outcome.PullRequest.Number
			item.Repo = canonicalRepo(session.Outcome.PullRequest.URL)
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
	byPull, dup := acceptedPulls(in.Pulls, in.Verdicts)
	if dup.number > 0 {
		out.Reason = "pull request " + dup.label() + " is listed more than once"
		return out
	}
	var sum big.Rat
	unknown := 0
	// Only an outcome that has a session in this input is in the denominator.
	// An accepted pull request with no linked session, including one outside
	// a --since window, is left out.
	outcomes := map[string]struct{}{}
	for _, session := range in.Sessions {
		if session.Pull <= 0 {
			continue
		}
		key, ok := byPull[pullID{repo: canonicalRepo(session.Repo), number: session.Pull}]
		if !ok {
			continue
		}
		outcomes[key] = struct{}{}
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
	// No mapped outcome is an empty denominator. Return before any division.
	if len(outcomes) == 0 {
		out.Status = "none"
		out.Reason = "no accepted outcomes"
		out.USD = ""
		return out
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

// pullID is one pull request. repo empty is the unnamed single repository.
// number is greater than zero when the id names a pull request.
type pullID struct {
	repo   string
	number int
}

func (id pullID) label() string {
	if id.repo == "" {
		return strconv.Itoa(id.number)
	}
	return id.repo + "#" + strconv.Itoa(id.number)
}

// acceptedPulls returns the accepted pull requests. A pull request is
// accepted when it is merged, a PASS verdict has the same task_id and the
// same tree, and no FAIL verdict has that same pair. Matching is
// fail-closed: an empty task id, a tree that is not a git object id, a
// verdict that is not exactly PASS, a FAIL beside that PASS, or a tree that
// only matches a different task is not a match. The second result is a pull
// request listed more than once in one repository, or the zero id.
func acceptedPulls(pulls []Pull, verdicts []Verdict) (map[pullID]string, pullID) {
	pass := map[string]struct{}{}
	fail := map[string]struct{}{}
	for _, verdict := range verdicts {
		if verdict.Status != "PASS" && verdict.Status != "FAIL" {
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
		key := outcomeKey(task, tree)
		if verdict.Status == "FAIL" {
			fail[key] = struct{}{}
			continue
		}
		pass[key] = struct{}{}
	}
	counts := map[pullID]int{}
	for _, pull := range pulls {
		if pull.Number <= 0 {
			continue
		}
		counts[pullID{repo: canonicalRepo(pull.Repo), number: pull.Number}]++
	}
	for id, n := range counts {
		if n > 1 {
			return nil, id
		}
	}
	byPull := map[pullID]string{}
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
		if _, blocked := fail[key]; blocked {
			continue
		}
		if _, ok := pass[key]; !ok {
			continue
		}
		byPull[pullID{repo: canonicalRepo(pull.Repo), number: pull.Number}] = key
	}
	return byPull, pullID{}
}

// canonicalRepo folds a repository identity so spellings of one repository
// compare equal. The result is lowercase. A www. host prefix is dropped.
// api.github.com/repos/owner/name is github.com/owner/name. A /pull/N or
// /pulls/N suffix is dropped, with or without a scheme. A trailing .git is
// dropped on owner/name and on a URL. An owner/name with no host stays
// owner/name. Empty stays empty. A local checkout path is compared as
// given after trimming.
func canonicalRepo(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		parsed, err := url.Parse(s)
		if err != nil || parsed.Host == "" {
			return strings.ToLower(s)
		}
		return hostRepo(parsed.Host, parsed.EscapedPath())
	}
	if rest, ok := strings.CutPrefix(s, "git@"); ok {
		host, path, found := strings.Cut(rest, ":")
		if found && host != "" && path != "" {
			return hostRepo(host, path)
		}
	}
	if strings.HasPrefix(s, "/") || strings.ContainsAny(s, " \t") {
		return s
	}
	if strings.Count(s, "/") == 1 {
		return strings.TrimSuffix(strings.ToLower(s), ".git")
	}
	host, path, ok := strings.Cut(s, "/")
	if ok && strings.Contains(host, ".") {
		return hostRepo(host, path)
	}
	return s
}

func hostRepo(host, path string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if rest, ok := strings.CutPrefix(host, "www."); ok && strings.Contains(rest, ".") {
		host = rest
	}
	path = strings.ToLower(strings.Trim(path, "/"))
	var parts []string
	for _, part := range strings.Split(path, "/") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if host == "api.github.com" {
		host = "github.com"
		if len(parts) > 0 && parts[0] == "repos" {
			parts = parts[1:]
		}
	}
	if len(parts) >= 3 && (parts[2] == "pull" || parts[2] == "pulls") {
		parts = parts[:2]
	}
	if len(parts) >= 2 {
		parts[1] = strings.TrimSuffix(parts[1], ".git")
		if parts[0] != "" && parts[1] != "" {
			return host + "/" + parts[0] + "/" + parts[1]
		}
	}
	if len(parts) == 1 {
		parts[0] = strings.TrimSuffix(parts[0], ".git")
	}
	return host + "/" + strings.Join(parts, "/")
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
