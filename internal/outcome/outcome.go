// Package outcome attaches a summarized session to a git commit, and optionally
// to a GitHub pull request. It does not call the network unless Options.Lookup
// is set. A session stays unlinked when the only candidate would be a guess.
// An sdf git hook event or an SDF-Session trailer names the session. The
// time-window heuristic runs only when neither one does.
package outcome

import (
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/accept"
	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/summary"
)

const defaultSlack = 2 * time.Second

// Options controls linking. Lookup nil means pull requests are not queried.
type Options struct {
	// Repo is a checkout the user named with --repo. It is not inferred.
	Repo string
	// Slack widens the session window for a heuristic committer-time match.
	// Zero selects two seconds. A negative value selects no slack.
	Slack time.Duration
	// Lookup queries GitHub. Leave it nil to stay offline.
	Lookup Lookup
	// GitHubNote is recorded when the user asked for GitHub and Lookup is nil.
	GitHubNote string
	// Acceptance is the merged pull requests and verdicts CPAO reads.
	// Nil means that evidence was not supplied. A supplied set that
	// matches nothing is a different result. It does not change MergedSessionCost.
	Acceptance *accept.Evidence
}

// Summarize is the report sdf serve's JSON routes and sdf decision graph
// read: summary.SummarizeWith over records with the default span view and
// cat, then Attach with opt. It applies no budget; a caller that reports
// one adds it to its own copy.
func Summarize(records []record.Record, cat *pricing.Catalog, opt Options) summary.Report {
	report := summary.SummarizeWith(records, false, cat)
	Attach(&report, opt)
	return report
}

// Attach fills Outcome on each session and MergedSessionCost on the report.
// It reads the local git directory only. Lookup is the only network path.
func Attach(report *summary.Report, opt Options) {
	if report == nil {
		return
	}
	slack := defaultSlack
	if opt.Slack < 0 {
		slack = 0
	} else if opt.Slack > 0 {
		slack = opt.Slack
	}
	linked := make([]*summary.SessionOutcome, len(report.Sessions))
	scan := &trailerScan{}
	for i := range report.Sessions {
		linked[i] = linkSession(report.Sessions[i], opt, slack, scan)
	}
	dropHeuristicsClaimedByStronger(report.Sessions, linked)
	dropSharedHeuristics(report.Sessions, linked)
	for i := range report.Sessions {
		if opt.Lookup != nil && linked[i].Status == "linked" {
			enrich(linked[i], report.Sessions[i].Repository, opt.Lookup)
		} else if linked[i].Status == "linked" && linked[i].Accepted == nil && linked[i].AcceptedReason == "" {
			linked[i].AcceptedReason = offlineReason(opt)
		}
		report.Sessions[i].Outcome = linked[i]
	}
	rolled := MergedSessionCost(report.Sessions)
	report.MergedSessionCost = &rolled
	cpao := accept.ForSessions(report.Sessions, opt.Acceptance)
	report.CPAO = &cpao
}

func offlineReason(opt Options) string {
	if opt.GitHubNote != "" {
		return opt.GitHubNote
	}
	return "merge status was not requested; pass --github to query pull requests"
}

func dropHeuristicsClaimedByStronger(sessions []summary.SessionSummary, linked []*summary.SessionOutcome) {
	claimed := map[string]string{}
	for i, item := range linked {
		if item == nil || item.Status != "linked" || item.Match == "heuristic" {
			continue
		}
		for _, commit := range item.Commits {
			claimed[item.Repo+"\x00"+commit.SHA] = sessions[i].SessionID
		}
	}
	for i, item := range linked {
		if item == nil || item.Status != "linked" || item.Match != "heuristic" || len(item.Commits) != 1 {
			continue
		}
		owner, ok := claimed[item.Repo+"\x00"+item.Commits[0].SHA]
		if !ok || owner == sessions[i].SessionID {
			continue
		}
		linked[i] = &summary.SessionOutcome{
			Status:         "unlinked",
			AcceptedReason: "commit is attributed to another session",
			Reason:         "commit " + item.Commits[0].SHA + " is attributed to " + owner,
		}
	}
}

func dropSharedHeuristics(sessions []summary.SessionSummary, linked []*summary.SessionOutcome) {
	owners := map[string][]int{}
	for i, item := range linked {
		if item.Status != "linked" || item.Match != "heuristic" || len(item.Commits) != 1 {
			continue
		}
		key := item.Repo + "\x00" + item.Commits[0].SHA
		owners[key] = append(owners[key], i)
	}
	for _, idxs := range owners {
		if len(idxs) < 2 {
			continue
		}
		names := make([]string, len(idxs))
		for n, idx := range idxs {
			names[n] = sessions[idx].SessionID
		}
		for _, idx := range idxs {
			linked[idx] = &summary.SessionOutcome{
				Status:         "unlinked",
				AcceptedReason: "commit also falls in another session",
				Reason:         "commit " + linked[idx].Commits[0].SHA + " also falls in " + strings.Join(otherIDs(names, sessions[idx].SessionID), ", "),
			}
		}
	}
}

func otherIDs(ids []string, self string) []string {
	var out []string
	for _, id := range ids {
		if id != self {
			out = append(out, id)
		}
	}
	return out
}

// mergedPRPolicy is the only policy: a session counts when its linked pull
// request is merged.
const mergedPRPolicy = "merged_pr"

// MergedSessionCost divides the computed cost of merged sessions by how many
// there are. Policy is merged_pr. A missing outcome, a duplicate commit, or a
// non-decimal cost leaves the figure unknown. A merged session with an
// unknown cost, and no other problem, is partial: the known sum is kept and
// nothing is divided. Zero merged sessions, when every outcome is known, is
// none, not zero.
func MergedSessionCost(sessions []summary.SessionSummary) summary.MergedSessionCost {
	out := summary.MergedSessionCost{Status: "unknown", Policy: mergedPRPolicy, Sessions: len(sessions)}
	if len(sessions) == 0 {
		out.Reason = "no sessions"
		return out
	}
	var (
		mergedCost    big.Rat
		merged        int
		unknownMerged int
		shas          = map[string]int{}
	)
	for _, session := range sessions {
		usd, knownCost := summary.KnownComputedUSD(session.ComputedCost)
		if !knownCost {
			out.UnknownCost++
		}
		if session.Outcome == nil || session.Outcome.Accepted == nil {
			out.UnknownOutcome++
			continue
		}
		if !*session.Outcome.Accepted {
			continue
		}
		merged++
		if !knownCost {
			unknownMerged++
			for _, commit := range session.Outcome.Commits {
				shas[commit.SHA]++
			}
			continue
		}
		part, ok := new(big.Rat).SetString(usd)
		if !ok {
			out.Reason = "merged session " + session.SessionID + " has a computed cost that is not a decimal"
			out.UnknownCount = unknownMerged
			return out
		}
		mergedCost.Add(&mergedCost, part)
		for _, commit := range session.Outcome.Commits {
			shas[commit.SHA]++
		}
	}
	out.UnknownCount = unknownMerged
	if out.UnknownOutcome > 0 {
		out.Reason = sessionsHave(out.UnknownOutcome, "no known outcome", "no known outcome")
		return out
	}
	for _, n := range shas {
		if n > 1 {
			out.Reason = "the same commit is linked to more than one merged session"
			return out
		}
	}
	if unknownMerged > 0 {
		total, ok := decimalString(&mergedCost)
		if !ok {
			out.Reason = "merged cost is not a terminating decimal"
			return out
		}
		out.Status = "partial"
		out.USD = ""
		out.PartialUSD = total
		out.MergedSessions = merged
		out.Reason = mergedUnknownCostReason(unknownMerged)
		return out
	}
	if merged == 0 {
		out.Status = "none"
		out.Reason = "no merged sessions"
		out.USD = ""
		return out
	}
	total, ok := decimalString(&mergedCost)
	if !ok {
		out.Reason = "merged cost is not a terminating decimal"
		return out
	}
	each := new(big.Rat).Quo(&mergedCost, big.NewRat(int64(merged), 1))
	text, exact := decimalString(each)
	if !exact {
		text = roundDecimal(each, 12)
		out.Note = "ratio rounded to 12 decimal places"
	}
	out.Status = "known"
	out.USD = text
	out.MergedSessions = merged
	out.MergedCostUSD = total
	out.Reason = ""
	if out.UnknownCost > 0 {
		out.Note = joinNote(out.Note, sessionsAreNotAccepted(out.UnknownCost))
	}
	return out
}

func sessionsHave(n int, singular, plural string) string {
	if n == 1 {
		return "1 session has " + singular
	}
	return fmt.Sprintf("%d sessions have %s", n, plural)
}

func mergedUnknownCostReason(n int) string {
	if n == 1 {
		return "1 merged session has unknown computed cost; partial total only"
	}
	return fmt.Sprintf("%d merged sessions have unknown computed cost; partial total only", n)
}

func sessionsAreNotAccepted(n int) string {
	if n == 1 {
		return "1 session has unknown computed cost and is not accepted"
	}
	return fmt.Sprintf("%d sessions have unknown computed cost and are not accepted", n)
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "; " + b
}

func decimalString(rat *big.Rat) (string, bool) {
	if rat.Sign() == 0 {
		return "0", true
	}
	neg := rat.Sign() < 0
	num := new(big.Int).Abs(rat.Num())
	den := new(big.Int).Set(rat.Denom())
	two := factor(den, 2)
	five := factor(den, 5)
	if den.Cmp(big.NewInt(1)) != 0 {
		return "", false
	}
	scale := two
	if five > scale {
		scale = five
	}
	if scale > 24 {
		return "", false
	}
	scaled := new(big.Int).Set(num)
	if scale > two {
		scaled.Mul(scaled, new(big.Int).Exp(big.NewInt(2), big.NewInt(int64(scale-two)), nil))
	}
	if scale > five {
		scaled.Mul(scaled, new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(scale-five)), nil))
	}
	digits := scaled.String()
	var text string
	if scale == 0 {
		text = digits
	} else if len(digits) <= scale {
		digits = strings.Repeat("0", scale-len(digits)+1) + digits
		point := len(digits) - scale
		text = digits[:point] + "." + strings.TrimRight(digits[point:], "0")
	} else {
		point := len(digits) - scale
		frac := strings.TrimRight(digits[point:], "0")
		text = digits[:point]
		if frac != "" {
			text += "." + frac
		}
	}
	if neg {
		return "-" + text, true
	}
	return text, true
}

func roundDecimal(rat *big.Rat, places int) string {
	return strings.TrimRight(strings.TrimRight(rat.FloatString(places), "0"), ".")
}

func factor(n *big.Int, p int64) int {
	base := big.NewInt(p)
	count := 0
	mod := new(big.Int)
	for {
		mod.Mod(n, base)
		if mod.Sign() != 0 {
			return count
		}
		n.Quo(n, base)
		count++
	}
}
