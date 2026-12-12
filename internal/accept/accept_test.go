package accept

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/summary"
)

func TestTwoSessionsOneOutcomeCountedOnce(t *testing.T) {
	got := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeA, sha2),
		session("s1", 1, "2"),
		session("s2", 1, "3"),
	))
	if got.Status != "known" || got.Outcomes != 1 || got.CostUSD != "5" || got.USD != "5" || got.UnknownCount != 0 || got.Policy != PolicyName {
		t.Fatalf("%+v", got)
	}
	if got.USD == "2.5" {
		t.Fatal("divided by sessions")
	}
}

func TestSameTaskAndTreeOnTwoPullsIsOneOutcome(t *testing.T) {
	in := Input{
		Pulls: []Pull{
			pull(1, "task-a", treeA, sha1, true),
			pull(2, "task-a", treeA, sha2, true),
		},
		Verdicts: []Verdict{pass("task-a", treeA, sha3)},
		Sessions: []Session{session("s1", 1, "2"), session("s2", 2, "4")},
	}
	got := Cost(in)
	if got.Status != "known" || got.Outcomes != 1 || got.CostUSD != "6" || got.USD != "6" {
		t.Fatalf("%+v", got)
	}
}

func TestMissingCostIsPartial(t *testing.T) {
	got := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeA, sha2),
		session("priced", 1, "3"),
		session("missing", 1, ""),
	))
	if got.Status != "partial" || got.USD != "" || got.PartialUSD != "3" || got.UnknownCount != 1 || got.Outcomes != 1 || got.Policy != PolicyName {
		t.Fatalf("%+v", got)
	}
	if got.Reason != "1 accepted session has unknown computed cost; partial total only" {
		t.Fatal(got.Reason)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "NaN") || strings.Contains(string(raw), "Inf") || strings.Contains(string(raw), `"usd"`) {
		t.Fatalf("partial json %s", raw)
	}
}

func TestNoAcceptanceDoesNotDivide(t *testing.T) {
	got := Cost(Input{
		Sessions: []Session{session("s", 1, "5")},
		Pulls:    []Pull{pull(1, "task-a", treeA, sha1, true)},
	})
	if got.Status != "none" || got.Reason != "no accepted outcomes" || got.USD != "" || got.PartialUSD != "" || got.Outcomes != 0 || got.CostUSD != "" {
		t.Fatalf("%+v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "NaN") || strings.Contains(text, "Inf") || strings.Contains(text, `"usd"`) {
		t.Fatalf("none json %s", text)
	}
	none := ForSessions([]summary.SessionSummary{{
		SessionID:    "s",
		ComputedCost: &pricing.Cost{Status: "known", USD: "5"},
	}}, nil)
	if none.Status != "none" || none.Reason != NoEvidenceReason || none.USD != "" || none.Policy != PolicyName || none.Outcomes != 0 {
		t.Fatalf("%+v", none)
	}
	supplied := ForSessions([]summary.SessionSummary{{
		SessionID:    "s",
		ComputedCost: &pricing.Cost{Status: "known", USD: "5"},
	}}, &Evidence{})
	if supplied.Status != "none" || supplied.Reason != "no accepted outcomes" || supplied.USD != "" {
		t.Fatalf("supplied empty evidence %+v", supplied)
	}
	text = summary.Format(summary.Report{
		Sessions:     []summary.SessionSummary{{SessionID: "s", Tool: "pi"}},
		Unattributed: []summary.Unattributed{},
		CPAO:         &none,
	})
	if !strings.Contains(text, "cpao_usd: none (policy=github_merge_tree, no acceptance evidence supplied)\n") {
		t.Fatalf("text\n%s", text)
	}
}

func TestNoSessionsIsUnknown(t *testing.T) {
	got := Cost(Input{})
	if got.Status != "unknown" || got.Reason != "no sessions" || got.USD != "" || got.Policy != PolicyName {
		t.Fatalf("%+v", got)
	}
}

func TestSquashCountsWhenTreesMatch(t *testing.T) {
	if sha1 == sha2 {
		t.Fatal("fixture shas must differ")
	}
	got := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeA, sha2),
		session("s", 1, "4"),
	))
	if got.Status != "known" || got.Outcomes != 1 || got.USD != "4" || got.CostUSD != "4" {
		t.Fatalf("tree match with a new merge sha: %+v", got)
	}
}

func TestTreeMismatchIsNotCounted(t *testing.T) {
	// Merge SHA equals submitted_sha. The trees differ, so this is not accepted.
	got := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeB, sha1),
		session("s", 1, "4"),
	))
	if got.Status != "none" || got.USD != "" || got.Outcomes != 0 || got.PartialUSD != "" {
		t.Fatalf("sha match must not override a different tree: %+v", got)
	}
	rebase := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeB, sha2),
		session("s", 1, "4"),
	))
	if rebase.Status != "none" || rebase.USD != "" || rebase.Outcomes != 0 {
		t.Fatalf("rebase tree mismatch: %+v", rebase)
	}
}

func TestSameTreeCountsOnlyThePullWhoseVerdictCarriesItsTaskID(t *testing.T) {
	in := Input{
		Pulls: []Pull{
			pull(1, "task-a", treeA, sha1, true),
			pull(2, "task-b", treeA, sha2, true),
		},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha3),
			{TaskID: "task-b", Tree: treeA, SubmittedSHA: sha3, Status: "FAIL"},
		},
		Sessions: []Session{
			session("owned", 1, "2"),
			session("other", 2, "9"),
		},
	}
	got := Cost(in)
	if got.Status != "known" || got.Outcomes != 1 || got.CostUSD != "2" || got.USD != "2" || got.UnknownCount != 0 {
		t.Fatalf("%+v", got)
	}
	if got.CostUSD == "11" || got.USD == "11" || got.USD == "5.5" || got.Outcomes == 2 {
		t.Fatalf("the other pull was counted: %+v", got)
	}
}

func TestDistinctOutcomesAreDivided(t *testing.T) {
	in := Input{
		Pulls: []Pull{
			pull(1, "task-a", treeA, sha1, true),
			pull(2, "task-b", treeB, sha2, true),
		},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha3),
			pass("task-b", treeB, sha3),
		},
		Sessions: []Session{session("a", 1, "2"), session("b", 2, "4")},
	}
	got := Cost(in)
	if got.Status != "known" || got.Outcomes != 2 || got.CostUSD != "6" || got.USD != "3" {
		t.Fatalf("%+v", got)
	}
}

func TestUnmergedAndEmptyTaskAreNotAccepted(t *testing.T) {
	open := Cost(fixture(pull(1, "task-a", treeA, sha1, false), pass("task-a", treeA, sha2), session("s", 1, "4")))
	if open.Status != "none" || open.USD != "" {
		t.Fatalf("unmerged %+v", open)
	}
	blank := Cost(fixture(pull(1, "", treeA, sha1, true), pass("", treeA, sha2), session("s", 1, "4")))
	if blank.Status != "none" || blank.USD != "" {
		t.Fatalf("empty task %+v", blank)
	}
	borrowed := Cost(Input{
		Pulls:    []Pull{pull(1, "task-b", treeA, sha1, true)},
		Verdicts: []Verdict{pass("task-a", treeA, sha2)},
		Sessions: []Session{session("s", 1, "4")},
	})
	if borrowed.Status != "none" || borrowed.USD != "" || borrowed.Outcomes != 0 {
		t.Fatalf("borrowed task %+v", borrowed)
	}
}

func TestTreeIDIsCaseInsensitive(t *testing.T) {
	upper := strings.ToUpper(treeA)
	got := Cost(fixture(pull(1, "task-a", upper, sha1, true), pass("task-a", treeA, sha2), session("s", 1, "1")))
	if got.Status != "known" || got.Outcomes != 1 || got.USD != "1" {
		t.Fatalf("%+v", got)
	}
	if Cost(fixture(pull(1, "Task-a", treeA, sha1, true), pass("task-a", treeA, sha2), session("s", 1, "1"))).Status != "none" {
		t.Fatal("task id comparison folded case")
	}
}

func TestNonDecimalCostIsUnknown(t *testing.T) {
	for _, usd := range []string{"NaN", "Inf", "+Inf", "Infinity", "nope", "-1"} {
		got := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeA, sha2), session("s", 1, usd)))
		if got.Status == "known" || got.USD != "" || strings.Contains(got.USD, "NaN") || strings.Contains(got.USD, "Inf") {
			t.Fatalf("%s -> %+v", usd, got)
		}
		if got.Status != "unknown" {
			t.Fatalf("%s status %+v", usd, got)
		}
	}
}

func TestRatioRoundsWhenItDoesNotTerminate(t *testing.T) {
	in := Input{
		Pulls: []Pull{
			pull(1, "task-a", treeA, sha1, true),
			pull(2, "task-b", treeB, sha2, true),
			pull(3, "task-c", treeC, sha3, true),
		},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha1),
			pass("task-b", treeB, sha1),
			pass("task-c", treeC, sha1),
		},
		Sessions: []Session{
			session("a", 1, "1"),
			session("b", 2, "0"),
			session("c", 3, "0"),
		},
	}
	got := Cost(in)
	if got.Status != "known" || got.Outcomes != 3 || got.CostUSD != "1" || got.USD != "0.333333333333" || got.Note != "ratio rounded to 12 decimal places" {
		t.Fatalf("%+v", got)
	}
}

func TestAcceptedPullWithNoSessionDoesNotInflateTheDenominator(t *testing.T) {
	in := Input{
		Pulls: []Pull{
			pull(12, "task-a", treeA, sha1, true),
			pull(13, "task-b", treeB, sha2, true),
		},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha3),
			pass("task-b", treeB, sha3),
		},
		Sessions: []Session{session("s", 12, "10")},
	}
	got := Cost(in)
	if got.Status != "known" || got.Outcomes != 1 || got.CostUSD != "10" || got.USD != "10" || got.UnknownCount != 0 {
		t.Fatalf("%+v", got)
	}
	if got.USD == "5" || got.Outcomes == 2 {
		t.Fatalf("unlinked pull request 13 was counted: %+v", got)
	}
}

func TestSinceWindowDropsOutcomesOutsideTheWindow(t *testing.T) {
	evidence := Input{
		Pulls: []Pull{
			pull(12, "task-a", treeA, sha1, true),
			pull(13, "task-b", treeB, sha2, true),
		},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha3),
			pass("task-b", treeB, sha3),
		},
	}
	all := Cost(Input{
		Pulls: evidence.Pulls, Verdicts: evidence.Verdicts,
		Sessions: []Session{session("in-window", 12, "10"), session("before-window", 13, "90")},
	})
	if all.Outcomes != 2 || all.USD != "50" {
		t.Fatalf("both sessions %+v", all)
	}
	// --since keeps the sessions inside the window and drops the rest.
	window := Cost(Input{
		Pulls: evidence.Pulls, Verdicts: evidence.Verdicts,
		Sessions: []Session{session("in-window", 12, "10")},
	})
	if window.Status != "known" || window.Outcomes != 1 || window.CostUSD != "10" || window.USD != "10" {
		t.Fatalf("window %+v", window)
	}
}

func TestSamePullNumberInTwoReposDoesNotCollide(t *testing.T) {
	in := Input{
		Pulls: []Pull{
			pullRepo("acme/one", 12, "task-a", treeA, sha1, true),
			pullRepo("acme/two", 12, "task-b", treeB, sha2, true),
		},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha3),
			pass("task-b", treeB, sha3),
		},
		Sessions: []Session{
			{ID: "a", Repo: "acme/one", Pull: 12, CostUSD: "2"},
			{ID: "b", Repo: "acme/two", Pull: 12, CostUSD: "8"},
		},
	}
	got := Cost(in)
	if got.Status != "known" || got.Outcomes != 2 || got.CostUSD != "10" || got.USD != "5" {
		t.Fatalf("%+v", got)
	}
	unnamed := Cost(Input{
		Pulls:    []Pull{pullRepo("acme/one", 12, "task-a", treeA, sha1, true)},
		Verdicts: []Verdict{pass("task-a", treeA, sha3)},
		Sessions: []Session{session("loose", 12, "2")},
	})
	if unnamed.Status != "none" || unnamed.Outcomes != 0 || unnamed.USD != "" {
		t.Fatalf("empty repo matched a named repo: %+v", unnamed)
	}
}

func TestPullURLMatchesHostOwnerName(t *testing.T) {
	yes := true
	sessions := []summary.SessionSummary{{
		SessionID:    "s",
		ComputedCost: &pricing.Cost{Status: "known", USD: "4"},
		Outcome: &summary.SessionOutcome{
			Accepted:    &yes,
			PullRequest: &summary.PullRequest{Number: 12, URL: "https://github.com/Acme/One/pull/12"},
		},
	}}
	got := ForSessions(sessions, &Evidence{
		Pulls:    []Pull{pullRepo("https://github.com/acme/one/pull/12", 12, "task-a", treeA, sha1, true)},
		Verdicts: []Verdict{pass("task-a", treeA, sha2)},
	})
	if got.Status != "known" || got.Outcomes != 1 || got.USD != "4" || got.CostUSD != "4" {
		t.Fatalf("%+v", got)
	}
	copied := SessionsFrom(sessions)
	if len(copied) != 1 || copied[0].Repo != "github.com/acme/one" || copied[0].Pull != 12 || copied[0].CostUSD != "4" {
		t.Fatalf("%+v", copied)
	}
}

func TestCanonicalRepoForms(t *testing.T) {
	const want = "github.com/acme/one"
	forms := []string{
		"github.com/Acme/One",
		"https://www.github.com/Acme/One/pull/12",
		"http://www.github.com/Acme/One.git",
		"github.com/acme/one/pull/12",
		"api.github.com/repos/acme/one/pulls/12",
		"https://api.github.com/repos/Acme/One/pulls/12",
		"https://github.com/Acme/One.git",
		"git@github.com:Acme/One.git",
	}
	for _, form := range forms {
		if got := canonicalRepo(form); got != want {
			t.Fatalf("%s -> %q, want %q", form, got, want)
		}
	}
	for _, form := range []string{"owner/name.git", "Owner/Name.GIT"} {
		if got := canonicalRepo(form); got != "owner/name" {
			t.Fatalf("%s -> %q, want owner/name", form, got)
		}
	}
	if got := canonicalRepo("owner/name"); got != "owner/name" {
		t.Fatalf("owner/name -> %q", got)
	}
	if canonicalRepo("github.com/acme/one") == canonicalRepo("owner/name") {
		t.Fatal("a hostless owner/name matched github.com/owner/name")
	}
}

func TestRepoSpellingsOfOnePullMatch(t *testing.T) {
	got := Cost(Input{
		Pulls:    []Pull{pullRepo("github.com/Acme/One", 12, "task-a", treeA, sha1, true)},
		Verdicts: []Verdict{pass("task-a", treeA, sha2)},
		Sessions: []Session{{
			ID: "s", Repo: "https://api.github.com/repos/acme/one/pulls/12", Pull: 12, CostUSD: "4",
		}},
	})
	if got.Status != "known" || got.Outcomes != 1 || got.USD != "4" || got.CostUSD != "4" {
		t.Fatalf("%+v", got)
	}
}

func TestFailAlongsidePassIsNotAccepted(t *testing.T) {
	got := Cost(Input{
		Pulls: []Pull{pull(1, "task-a", treeA, sha1, true)},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha2),
			{TaskID: "task-a", Tree: treeA, SubmittedSHA: sha3, Status: "FAIL"},
		},
		Sessions: []Session{session("s", 1, "10")},
	})
	if got.Status != "none" || got.Outcomes != 0 || got.USD != "" || got.CostUSD != "" {
		t.Fatalf("PASS+FAIL counted %+v", got)
	}
	otherTree := Cost(Input{
		Pulls: []Pull{pull(1, "task-a", treeA, sha1, true)},
		Verdicts: []Verdict{
			pass("task-a", treeA, sha2),
			{TaskID: "task-a", Tree: treeB, SubmittedSHA: sha3, Status: "FAIL"},
		},
		Sessions: []Session{session("s", 1, "10")},
	})
	if otherTree.Status != "known" || otherTree.Outcomes != 1 || otherTree.USD != "10" {
		t.Fatalf("FAIL on another tree blocked the PASS: %+v", otherTree)
	}
}

func TestUnknownCostOnAnotherPullIsNotCounted(t *testing.T) {
	got := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeA, sha2),
		session("priced", 1, "4"),
		session("other", 2, ""),
	))
	if got.Status != "known" || got.USD != "4" || got.UnknownCount != 0 || got.Outcomes != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestDuplicatePullNumberIsUnknown(t *testing.T) {
	in := Input{
		Pulls: []Pull{
			pull(1, "task-a", treeA, sha1, true),
			pull(1, "task-a", treeB, sha2, true),
		},
		Verdicts: []Verdict{pass("task-a", treeA, sha3)},
		Sessions: []Session{session("s", 1, "4")},
	}
	got := Cost(in)
	if got.Status != "unknown" || got.USD != "" || got.Outcomes != 0 || !strings.Contains(got.Reason, "pull request 1") {
		t.Fatalf("%+v", got)
	}
}

func TestSessionsFromReadsPullAndCost(t *testing.T) {
	yes := true
	sessions := []summary.SessionSummary{
		{
			SessionID:    "a",
			ComputedCost: &pricing.Cost{Status: "known", USD: "2"},
			Outcome:      &summary.SessionOutcome{Accepted: &yes, PullRequest: &summary.PullRequest{Number: 7, Merged: true}},
		},
		{
			SessionID:    "b",
			ComputedCost: &pricing.Cost{Status: "unknown"},
			Outcome:      &summary.SessionOutcome{Accepted: &yes, PullRequest: &summary.PullRequest{Number: 7, Merged: true}},
		},
		{
			SessionID:    "loose",
			ComputedCost: &pricing.Cost{Status: "known", USD: "9"},
		},
	}
	got := ForSessions(sessions, &Evidence{
		Pulls:    []Pull{pull(7, "task-a", treeA, sha1, true)},
		Verdicts: []Verdict{pass("task-a", treeA, sha2)},
	})
	if got.Status != "partial" || got.Outcomes != 1 || got.PartialUSD != "2" || got.UnknownCount != 1 || got.USD != "" || got.Sessions != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestTextLineNamesThePolicy(t *testing.T) {
	known := Cost(fixture(pull(1, "task-a", treeA, sha1, true), pass("task-a", treeA, sha2), session("s", 1, "2")))
	text := summary.Format(summary.Report{
		Sessions:     []summary.SessionSummary{{SessionID: "s", Tool: "pi"}},
		Unattributed: []summary.Unattributed{},
		CPAO:         &known,
	})
	want := "cpao_usd: 2 (policy=github_merge_tree, outcomes=1, cost_usd=2)\n"
	if !strings.Contains(text, want) {
		t.Fatalf("missing %q in\n%s", want, text)
	}
}

const (
	treeA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	treeB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	treeC = "cccccccccccccccccccccccccccccccccccccccc"
	sha1  = "1111111111111111111111111111111111111111"
	sha2  = "2222222222222222222222222222222222222222"
	sha3  = "3333333333333333333333333333333333333333"
)

func fixture(p Pull, v Verdict, sessions ...Session) Input {
	return Input{Pulls: []Pull{p}, Verdicts: []Verdict{v}, Sessions: sessions}
}

func pull(number int, task, tree, mergeSHA string, merged bool) Pull {
	return pullRepo("", number, task, tree, mergeSHA, merged)
}

func pullRepo(repo string, number int, task, tree, mergeSHA string, merged bool) Pull {
	return Pull{Repo: repo, Number: number, Merged: merged, TaskID: task, Tree: tree, MergeSHA: mergeSHA}
}

func pass(task, tree, submitted string) Verdict {
	return Verdict{TaskID: task, Tree: tree, SubmittedSHA: submitted, Status: "PASS"}
}

func session(id string, pullNumber int, usd string) Session {
	return Session{ID: id, Pull: pullNumber, CostUSD: usd}
}
