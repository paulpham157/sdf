package brief_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/brief"
)

func TestClassifyRanksLockedConstraintsFirst(t *testing.T) {
	ship := rec("ship-it", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Push the branch now.")
	ship.Blocked = true
	postgres := rec("use-postgres", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Store telemetry in Postgres.")
	postgres.Conflicted = true
	old := rec("old-ban", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveSuperseded, "Do not push, ever.")
	old.Blocked = true
	withdrawn := rec("withdrawn", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveRetracted, "Do not merge.")
	withdrawn.Conflicted = true
	gone := rec("gone", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveSuperseded, "Use a remote database.")
	gone.Conflicted = true
	g := decision.Graph{
		Decisions: []decision.Record{
			rec("keep-local", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Keep the store on this machine."),
			ship,
			postgres,
			rec("dont-push", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Do not push until the user says so."),
			old,
			withdrawn,
			rec("maybe", decision.StatusHypothesis, decision.DecidedByUser, decision.EffectiveActive, "Maybe ban deploys."),
			rec("plain", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Rename the binary later."),
			gone,
		},
		Edges: []decision.Edge{
			{Relation: decision.RelConstrains, From: decision.Endpoint{Kind: decision.KindDecision, Ref: "keep-local"}, To: decision.Endpoint{Kind: decision.KindSession, Ref: "sess-1"}},
			edge(decision.RelBlocks, "which-db", "ship-it"),
			edge(decision.RelConflictsWith, "use-postgres", "ship-it"),
			edge(decision.RelSupersedes, "dont-push", "old-ban"),
		},
	}
	got := brief.Classify(g)
	want := []brief.Item{
		{ID: "dont-push", Kind: brief.KindConstraint, Statement: "Do not push until the user says so.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser, DecidedByLegacy: true, Locked: true},
		{ID: "keep-local", Kind: brief.KindConstraint, Statement: "Keep the store on this machine.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByAgent, DecidedByLegacy: true, Locked: false},
		{ID: "ship-it", Kind: brief.KindBlocked, Statement: "Push the branch now.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByAgent, DecidedByLegacy: true, Locked: false},
		{ID: "use-postgres", Kind: brief.KindConflicting, Statement: "Store telemetry in Postgres.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByAgent, DecidedByLegacy: true, Locked: false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d items, want %d: %+v", len(got), len(want), ids(got))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("item %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestClassifyLoginIsLockedAndAgentIsNot(t *testing.T) {
	login := rec("dont-push", decision.StatusDecision, "paulpham157", decision.EffectiveActive, "Do not push until the user says so.")
	login.Blocked = true
	agent := rec("rename", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Rename the binary later.")
	keep := rec("keep-local", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Keep the store on this machine.")
	hyp := rec("maybe", decision.StatusHypothesis, "paulpham157", decision.EffectiveActive, "Maybe ban deploys.")
	hyp.Blocked = true
	bad := rec("spaces", decision.StatusDecision, "not a login", decision.EffectiveActive, "Store it somewhere.")
	g := decision.Graph{
		Decisions: []decision.Record{
			rec("old", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Do not merge."),
			login,
			agent,
			keep,
			hyp,
			bad,
		},
		Edges: []decision.Edge{
			{Relation: decision.RelConstrains, From: decision.Endpoint{Kind: decision.KindDecision, Ref: "keep-local"}, To: decision.Endpoint{Kind: decision.KindSession, Ref: "sess"}},
		},
	}
	got := brief.Classify(g)
	want := []brief.Item{
		{ID: "dont-push", Kind: brief.KindConstraint, Statement: "Do not push until the user says so.", Status: decision.StatusDecision, DecidedBy: "paulpham157", Locked: true},
		{ID: "old", Kind: brief.KindConstraint, Statement: "Do not merge.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser, DecidedByLegacy: true, Locked: true},
		{ID: "keep-local", Kind: brief.KindConstraint, Statement: "Keep the store on this machine.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByAgent, DecidedByLegacy: true, Locked: false},
		{ID: "maybe", Kind: brief.KindBlocked, Statement: "Maybe ban deploys.", Status: decision.StatusHypothesis, DecidedBy: "paulpham157", Locked: false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("item %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	trimmed := brief.Trim(got, 0, -1, nil)
	if trimmed.OmittedLocked != 0 || len(trimmed.Items) != 2 || trimmed.Items[0].ID != "dont-push" || !trimmed.Items[0].Locked || trimmed.Items[1].ID != "old" || trimmed.Omitted != 2 {
		t.Fatalf("max-items 0 dropped a locked login: %+v", trimmed)
	}
}

func TestOSSourceIsNotALockedConstraint(t *testing.T) {
	local := rec("from-os", decision.StatusDecision, "ada", decision.EffectiveActive, "Keep notes in the repo.")
	local.DecidedBySource = decision.DecidedBySourceOS
	routine := rec("routine", decision.StatusDecision, "ada", decision.EffectiveActive, "Write the note down.")
	routine.DecidedBySource = decision.DecidedBySourceOS
	login := rec("dont-push", decision.StatusDecision, "paulpham157", decision.EffectiveActive, "Do not push until the user says so.")
	flagged := rec("keep-go", decision.StatusDecision, "octocat", decision.EffectiveActive, "Keep the driver pure Go.")
	flagged.DecidedBySource = decision.DecidedBySourceFlag
	g := decision.Graph{
		Decisions: []decision.Record{routine, local, login, flagged},
		Edges: []decision.Edge{
			{Relation: decision.RelConstrains, From: decision.Endpoint{Kind: decision.KindDecision, Ref: "from-os"}, To: decision.Endpoint{Kind: decision.KindSession, Ref: "sess"}},
		},
	}
	got := brief.Classify(g)
	if len(got) != 3 || got[0].ID != "keep-go" || !got[0].Locked || got[0].DecidedBySource != decision.DecidedBySourceFlag || got[1].ID != "dont-push" || !got[1].Locked || got[1].DecidedBySource != "" || got[2].ID != "from-os" || got[2].Locked || got[2].Kind != brief.KindConstraint || got[2].DecidedBySource != decision.DecidedBySourceOS {
		t.Fatalf("%+v", got)
	}
	trimmed := brief.Trim(got, 0, -1, nil)
	if trimmed.Omitted != 1 || trimmed.OmittedLocked != 0 || len(trimmed.Items) != 2 || trimmed.Items[0].ID != "keep-go" || trimmed.Items[1].ID != "dont-push" {
		t.Fatalf("os-sourced row was exempt from max-items: %+v", trimmed)
	}
	text := brief.FormatText(brief.Trim([]brief.Item{got[2]}, 15, -1, nil))
	if !strings.Contains(text, "ada (local)") {
		t.Fatalf("local marker missing:\n%s", text)
	}
	js := brief.JSONBytes(brief.Trim([]brief.Item{got[2]}, 15, -1, nil))
	if !strings.Contains(string(js), `"decided_by_source": "os"`) {
		t.Fatalf("json omitted the os source: %s", js)
	}
}

func TestClassifyUserDecisionStaysAConstraintWhenItAlsoConflicts(t *testing.T) {
	user := rec("use-sqlite", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Keep the collector store in SQLite.")
	user.Conflicted = true
	user.Blocked = true
	other := rec("use-postgres", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Store telemetry in Postgres.")
	other.Conflicted = true
	g := decision.Graph{
		Decisions: []decision.Record{user, other},
		Edges: []decision.Edge{
			edge(decision.RelConflictsWith, "use-postgres", "use-sqlite"),
		},
	}
	got := brief.Classify(g)
	if len(got) != 2 || got[0].ID != "use-sqlite" || got[0].Kind != brief.KindConstraint || !got[0].Locked || got[1].ID != "use-postgres" || got[1].Kind != brief.KindConflicting {
		t.Fatalf("%+v", got)
	}
}

func TestClassifyIncludesBlockedAndConflictingHypotheses(t *testing.T) {
	blockedQ := rec("which-db", decision.StatusHypothesis, decision.DecidedByAgent, decision.EffectiveActive, "Pick the store.")
	blockedQ.Blocked = true
	conflictQ := rec("maybe-postgres", decision.StatusHypothesis, decision.DecidedByAgent, decision.EffectiveActive, "Maybe use Postgres.")
	conflictQ.Conflicted = true
	userQ := rec("maybe-ban", decision.StatusHypothesis, decision.DecidedByUser, decision.EffectiveActive, "Maybe ban deploys.")
	userQ.Blocked = true
	old := rec("old-ban", decision.StatusHypothesis, decision.DecidedByUser, decision.EffectiveSuperseded, "Do not push, ever.")
	old.Blocked = true
	gone := rec("withdrawn", decision.StatusHypothesis, decision.DecidedByAgent, decision.EffectiveRetracted, "Forget the ban.")
	gone.Conflicted = true
	g := decision.Graph{Decisions: []decision.Record{
		blockedQ,
		userQ,
		rec("dont-push", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Do not push until the user says so."),
		conflictQ,
		old,
		gone,
	}}
	got := brief.Classify(g)
	want := []string{"constraint:dont-push", "blocked:which-db", "blocked:maybe-ban", "conflicting:maybe-postgres"}
	if gotIDs := strings.Join(ids(got), ","); gotIDs != strings.Join(want, ",") {
		t.Fatalf("got %s", gotIDs)
	}
	for _, item := range got {
		if item.Status == decision.StatusHypothesis && item.Kind == brief.KindConstraint {
			t.Fatalf("hypothesis classified as a constraint: %+v", item)
		}
	}
	if got[0].Locked != true || got[1].Status != decision.StatusHypothesis || got[2].DecidedBy != decision.DecidedByUser {
		t.Fatalf("%+v", got)
	}
}

func TestClassifyEmptyGraph(t *testing.T) {
	got := brief.Classify(decision.Graph{})
	if got == nil || len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestTrimItemCapAndOmittedLine(t *testing.T) {
	items := []brief.Item{
		{ID: "a", Kind: brief.KindConstraint, Statement: "one", Status: "decision", DecidedBy: "user", Locked: true},
		{ID: "b", Kind: brief.KindConstraint, Statement: "two", Status: "decision", DecidedBy: "agent"},
		{ID: "c", Kind: brief.KindBlocked, Statement: "three", Status: "decision", DecidedBy: "agent"},
	}
	got := brief.Trim(items, 2, -1, nil)
	if got.Omitted != 1 || len(got.Items) != 2 || got.Items[0].ID != "a" || got.Items[1].ID != "b" {
		t.Fatalf("%+v", got)
	}
	text := brief.FormatText(got)
	if !strings.HasSuffix(text, "1 more: run sdf decision list\n") {
		t.Fatalf("%q", text)
	}
	if strings.Contains(text, "three") {
		t.Fatalf("dropped item still present: %q", text)
	}
	full := brief.Trim(items, 15, -1, nil)
	if full.Omitted != 0 || strings.Contains(brief.FormatText(full), "more:") {
		t.Fatalf("uncapped %+v %q", full, brief.FormatText(full))
	}
}

func TestTrimByteCapDropsAnotherItem(t *testing.T) {
	items := []brief.Item{
		{ID: "a", Kind: brief.KindConstraint, Statement: strings.Repeat("A", 40), Status: "decision", DecidedBy: "user", Locked: true},
		{ID: "b", Kind: brief.KindBlocked, Statement: strings.Repeat("B", 40), Status: "decision", DecidedBy: "agent"},
		{ID: "c", Kind: brief.KindConflicting, Statement: strings.Repeat("C", 40), Status: "decision", DecidedBy: "agent"},
	}
	render := func(r brief.Result) []byte { return []byte(brief.FormatText(r)) }
	one := brief.FormatText(brief.Result{Items: items[:1], Omitted: 2})
	two := brief.FormatText(brief.Result{Items: items[:2], Omitted: 1})
	if len(one) >= len(two) {
		t.Fatalf("one %d two %d", len(one), len(two))
	}
	got := brief.Trim(items, 15, len(one), render)
	if got.Omitted != 2 || len(got.Items) != 1 || got.Items[0].ID != "a" {
		t.Fatalf("%+v", got)
	}
	if brief.FormatText(got) != one {
		t.Fatalf("got %q want %q", brief.FormatText(got), one)
	}
	// The omitted note is kept even when it alone is over the cap. The locked
	// rule is among the drops, so the footer names it.
	note := brief.Trim(items, 15, 1, render)
	if note.Omitted != 3 || note.OmittedLocked != 1 || len(note.Items) != 0 || brief.FormatText(note) != "3 more (1 locked): run sdf decision list\n" {
		t.Fatalf("%+v %q", note, brief.FormatText(note))
	}
}

func TestFormatJSONShape(t *testing.T) {
	ship := rec("ship-it", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Push the branch now.")
	ship.Blocked = true
	postgres := rec("use-postgres", decision.StatusDecision, decision.DecidedByAgent, decision.EffectiveActive, "Store telemetry in Postgres.")
	postgres.Conflicted = true
	g := decision.Graph{
		Decisions: []decision.Record{
			ship,
			postgres,
			rec("dont-push", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Do not push until the user says so."),
		},
	}
	got := brief.JSONBytes(brief.Select(g, 15, -1, nil))
	want := `{
  "items": [
    {
      "id": "dont-push",
      "kind": "constraint",
      "statement": "Do not push until the user says so.",
      "status": "decision",
      "decided_by": "user",
      "decided_by_legacy": true,
      "locked": true
    },
    {
      "id": "ship-it",
      "kind": "blocked",
      "statement": "Push the branch now.",
      "status": "decision",
      "decided_by": "agent",
      "decided_by_legacy": true,
      "locked": false
    },
    {
      "id": "use-postgres",
      "kind": "conflicting",
      "statement": "Store telemetry in Postgres.",
      "status": "decision",
      "decided_by": "agent",
      "decided_by_legacy": true,
      "locked": false
    }
  ],
  "omitted": 0,
  "omitted_locked": 0
}
`
	if string(got) != want {
		t.Fatalf("json\n%s\nwant\n%s", got, want)
	}
	var doc struct {
		Items []struct {
			ID        string `json:"id"`
			Kind      string `json:"kind"`
			Statement string `json:"statement"`
			Status    string `json:"status"`
			DecidedBy string `json:"decided_by"`
			Locked    bool   `json:"locked"`
		} `json:"items"`
		Omitted int `json:"omitted"`
	}
	if err := json.Unmarshal(got, &doc); err != nil || doc.Omitted != 0 || len(doc.Items) != 3 {
		t.Fatalf("%v %+v", err, doc)
	}
}

func TestFormatTextQuotesATab(t *testing.T) {
	text := brief.FormatText(brief.Result{Items: []brief.Item{{
		ID: "a", Kind: brief.KindConstraint, Statement: "keep\tit", Status: "decision", DecidedBy: "user", Locked: true,
	}}})
	if !strings.Contains(text, `"keep\tit"`) || strings.Contains(text, "keep\tit") {
		t.Fatalf("%q", text)
	}
}

func TestClassifyNewestLockedRuleSurvivesTheCaps(t *testing.T) {
	textRender := func(r brief.Result) []byte { return []byte(brief.FormatText(r)) }

	// Repro A: four long user rules, then the ban. The ban is newest, so it
	// is kept, and each long statement is cut to the per-item budget.
	var long decision.Graph
	for i := 1; i <= 4; i++ {
		long.Decisions = append(long.Decisions, rec(fmt.Sprintf("rule%d", i), decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, strings.Repeat("x", 480)))
	}
	long.Decisions = append(long.Decisions, rec("no-push", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Never push without explicit OK"))
	ranked := brief.Classify(long)
	if ranked[0].ID != "no-push" {
		t.Fatalf("newest locked rule first, got %v", ids(ranked))
	}
	for _, item := range ranked[1:] {
		if len(item.Statement) > 200 || !strings.HasSuffix(item.Statement, "…") {
			t.Fatalf("statement not cut: %d %q", len(item.Statement), item.Statement)
		}
	}
	text := brief.FormatText(brief.Trim(ranked, 15, 2048, textRender))
	if !strings.Contains(text, "\tno-push\t") {
		t.Fatalf("no-push missing:\n%s", text)
	}

	// Newest-first still puts the ban ahead of older locked rules, and the
	// item cap does not drop any locked rule.
	var many decision.Graph
	for i := 0; i < 20; i++ {
		many.Decisions = append(many.Decisions, rec(fmt.Sprintf("u%05d", i), decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "a rule"))
	}
	many.Decisions = append(many.Decisions, rec("no-push", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Never push without explicit OK"))
	ranked = brief.Classify(many)
	got := brief.Trim(ranked, 15, 2048, textRender)
	text = brief.FormatText(got)
	if got.Omitted != 0 || got.OmittedLocked != 0 || !strings.HasPrefix(text, "constraint\tno-push\t") || !strings.Contains(text, "u00000") {
		t.Fatalf("omitted %d locked %d\n%s", got.Omitted, got.OmittedLocked, text)
	}
}

func TestEveryLockedRuleSurvivesDefaultCaps(t *testing.T) {
	textRender := func(r brief.Result) []byte { return []byte(brief.FormatText(r)) }
	jsonRender := func(r brief.Result) []byte { return brief.JSONBytes(r) }

	// Repro 1: the ban is the oldest of 21 short user rules. The item cap
	// used to drop it. It stays, in text and JSON.
	var older decision.Graph
	older.Decisions = append(older.Decisions, rec("no-push", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Never push without explicit OK"))
	for i := 0; i < 20; i++ {
		older.Decisions = append(older.Decisions, rec(fmt.Sprintf("u%05d", i), decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "a rule"))
	}
	ranked := brief.Classify(older)
	textGot := brief.Trim(ranked, 15, 2048, textRender)
	text := brief.FormatText(textGot)
	// Twenty-one indented JSON records do not fit in 2048 bytes even at the
	// statement floor, so the JSON check uses a byte cap that is not the
	// limiting factor. The item cap of 15 would have dropped no-push before.
	js := brief.JSONBytes(brief.Trim(ranked, 15, -1, jsonRender))
	if textGot.OmittedLocked != 0 || !strings.Contains(text, "\tno-push\t") || !strings.Contains(string(js), `"id": "no-push"`) {
		t.Fatalf("text omitted %d\n%s\njson %s", textGot.OmittedLocked, text, js)
	}

	// Repro 2: the ban is oldest, then long rules. The byte cap used to
	// drop it. Statements shrink so every locked rule still appears.
	var wide decision.Graph
	wide.Decisions = append(wide.Decisions, rec("no-push", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, "Never push without explicit OK"))
	for i := 0; i < 10; i++ {
		wide.Decisions = append(wide.Decisions, rec(fmt.Sprintf("w%02d", i), decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, strings.Repeat("x", 200)))
	}
	ranked = brief.Classify(wide)
	textGot = brief.Trim(ranked, 15, 2048, textRender)
	text = brief.FormatText(textGot)
	// JSON of the text selection carries no-push. A JSON trim at 2048 bytes
	// may still drop the oldest locked rules: eleven indented records do not
	// fit there even at the 40-byte statement floor.
	js = brief.JSONBytes(textGot)
	if textGot.OmittedLocked != 0 || len(textGot.Items) != 11 || !strings.Contains(text, "\tno-push\t") || !strings.Contains(string(js), `"id": "no-push"`) {
		t.Fatalf("text kept %d locked %d\n%s\njson %s", len(textGot.Items), textGot.OmittedLocked, text, js)
	}
	shrunk := false
	for _, item := range textGot.Items {
		if item.ID != "no-push" && len(item.Statement) < 200 {
			shrunk = true
		}
	}
	if !shrunk {
		t.Fatal("locked statements were not shortened to fit")
	}
}

func TestPathologicalLockedDropNamesThem(t *testing.T) {
	items := make([]brief.Item, 5)
	for i := range items {
		items[i] = brief.Item{
			ID: fmt.Sprintf("n%d", i), Kind: brief.KindConstraint,
			Statement: strings.Repeat("x", 200), Status: "decision",
			DecidedBy: "user", Locked: true,
		}
	}
	render := func(r brief.Result) []byte { return []byte(brief.FormatText(r)) }
	got := brief.Trim(items, 15, 120, render)
	text := brief.FormatText(got)
	if got.OmittedLocked == 0 || !strings.Contains(text, "\tn0\t") || strings.Contains(text, "\tn4\t") {
		t.Fatalf("%+v\n%s", got, text)
	}
	wantFoot := fmt.Sprintf("%d more (%d locked): run sdf decision list\n", got.Omitted, got.OmittedLocked)
	if !strings.HasSuffix(text, wantFoot) || got.Omitted < got.OmittedLocked {
		t.Fatalf("footer %q omitted %d locked %d", text, got.Omitted, got.OmittedLocked)
	}
	jsGot := brief.Trim(items, 15, 800, func(r brief.Result) []byte { return brief.JSONBytes(r) })
	js := brief.JSONBytes(jsGot)
	if jsGot.OmittedLocked == 0 || !strings.Contains(string(js), `"id": "n0"`) || strings.Contains(string(js), `"id": "n4"`) {
		t.Fatalf("%+v\n%s", jsGot, js)
	}
	if !strings.Contains(string(js), fmt.Sprintf("\"omitted_locked\": %d", jsGot.OmittedLocked)) {
		t.Fatalf("%s", js)
	}
}

func TestStatementBudgetCountsTheQuotedField(t *testing.T) {
	tabs := strings.Repeat("\t", 500)
	esc := strings.Repeat("\x1b", 500)
	for _, statement := range []string{tabs, esc} {
		g := decision.Graph{Decisions: []decision.Record{
			rec("noisy", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, statement),
		}}
		got := brief.Classify(g)
		if len(got) != 1 {
			t.Fatal(got)
		}
		text := brief.FormatText(brief.Result{Items: got})
		field := quotedOrRaw(got[0].Statement)
		if len(field) > 200 || strings.Contains(field, "\t") || strings.Contains(field, "\x1b") {
			t.Fatalf("rendered %d %q\nline %q", len(field), field, text)
		}
	}
	zwj := "👩\u200d💻"
	text := brief.FormatText(brief.Result{Items: []brief.Item{{
		ID: "emoji", Kind: brief.KindConstraint, Statement: zwj, Status: "decision", DecidedBy: "user", Locked: true,
	}}})
	if !strings.Contains(text, zwj) || strings.Contains(text, `\u200d`) {
		t.Fatalf("%q", text)
	}
}

func quotedOrRaw(s string) string {
	if strings.Contains(s, "\t") || strings.Contains(s, "\x1b") || strings.HasPrefix(s, `"`) {
		return fmt.Sprintf("%q", s)
	}
	return s
}

func TestLimitStatementCutsOnARune(t *testing.T) {
	// 'à' is two bytes. 101 of them is 202 bytes, past the 200-byte budget.
	statement := strings.Repeat("à", 101)
	g := decision.Graph{Decisions: []decision.Record{
		rec("ban", decision.StatusDecision, decision.DecidedByUser, decision.EffectiveActive, statement),
	}}
	got := brief.Classify(g)
	if len(got) != 1 {
		t.Fatal(got)
	}
	s := got[0].Statement
	if !utf8.ValidString(s) || len(s) > 200 || !strings.HasSuffix(s, "…") || strings.Contains(s, "\u00c3") && !strings.Contains(s, "à") {
		t.Fatalf("cut %d %q", len(s), s)
	}
}

func TestFormatTextKeepsVietnameseAndQuotesALeadingQuote(t *testing.T) {
	text := brief.FormatText(brief.Result{Items: []brief.Item{{
		ID: "khong-day", Kind: brief.KindConstraint, Statement: "Không đẩy khi chưa được đồng ý", Status: "decision", DecidedBy: "user", Locked: true,
	}}})
	if !strings.Contains(text, "Không đẩy khi chưa được đồng ý") || strings.Contains(text, `\u`) {
		t.Fatalf("%q", text)
	}
	quoted := brief.FormatText(brief.Result{Items: []brief.Item{{
		ID: "q", Kind: brief.KindConstraint, Statement: `"hello"`, Status: "decision", DecidedBy: "user", Locked: true,
	}}})
	if !strings.Contains(quoted, `"\"hello\""`) {
		t.Fatalf("%q", quoted)
	}
}

func TestTrimSkipsAnItemThatDoesNotFit(t *testing.T) {
	items := []brief.Item{
		{ID: "huge", Kind: brief.KindConstraint, Statement: strings.Repeat("H", 400), Status: "decision", DecidedBy: "agent"},
		{ID: "small", Kind: brief.KindBlocked, Statement: "ok", Status: "decision", DecidedBy: "agent"},
	}
	render := func(r brief.Result) []byte { return []byte(brief.FormatText(r)) }
	// Room for the footer and the short line, not the long one.
	small := brief.FormatText(brief.Result{Items: items[1:2], Omitted: 1})
	got := brief.Trim(items, 15, len(small), render)
	text := brief.FormatText(got)
	if got.Omitted != 1 || !strings.Contains(text, "\tsmall\t") || strings.Contains(text, "huge") {
		t.Fatalf("%+v %q", got, text)
	}
}

func TestTrimTenThousandDecisions(t *testing.T) {
	const (
		smallN = 1000
		largeN = 10000
		// Per decision, a linear trim costs about the same at both sizes,
		// so an equal amount of work at smallN and largeN has a ratio
		// near 1. Re-encoding a growing prefix is about largeN/smallN
		// (10). A nested scan is about 2, and an n²/2 triangle is just
		// over 1.5. Under load the median is usually 0.7-1.3.
		// The limit is 1.5.
		maxScale = 1.5
	)
	render := func(r brief.Result) []byte { return brief.JSONBytes(r) }
	large := lockedConstraints(largeN)
	// Past this budget the trim is not the linear algorithm. The call
	// runs in another goroutine. When the budget elapses its context is
	// cancelled and that goroutine must return. The race detector is
	// allowed 10x. This is a CI guard, not a product SLA.
	budget := 5 * time.Second
	if raceEnabled {
		budget *= 10
	}

	var probes int
	trimOnce(t, large, func(_ context.Context, r brief.Result) []byte {
		probes++
		return render(r)
	}, budget)
	// render tells text from JSON and runs a constant number of times.
	// One call per decision would be thousands of probes.
	if probes > 8 {
		t.Fatalf("render called %d times; want a constant probe, not one per decision", probes)
	}

	small := lockedConstraints(smallN)
	smallAllocs := int64(testing.AllocsPerRun(1, func() {
		brief.Trim(small, len(small), 1<<30, render)
	}))
	largeAllocs := int64(testing.AllocsPerRun(1, func() {
		brief.Trim(large, len(large), 1<<30, render)
	}))
	if smallAllocs < 1 {
		t.Fatalf("baseline allocs %d", smallAllocs)
	}
	// Allocations per decision, large against small.
	perAlloc := float64(largeAllocs) * float64(smallN) / float64(smallAllocs*largeN)
	if perAlloc > maxScale {
		t.Fatalf("%d decisions allocated %d, %d allocated %d (%.2fx per decision, limit %.1f)",
			smallN, smallAllocs, largeN, largeAllocs, perAlloc, maxScale)
	}

	// -short still compares 1k and 10k, with one large pass per trial and
	// three trials, so a super-linear trim fails without the five-trial
	// sample. Under load the median is usually 0.7-1.3. The limit stays 1.5.
	repsLarge, trials := 2, 5
	if testing.Short() {
		repsLarge, trials = 1, 3
	}
	ctxRender := func(_ context.Context, r brief.Result) []byte { return render(r) }
	assertTrimScales(t, small, large, ctxRender, budget, repsLarge, trials, maxScale)
}

// assertTrimScales trims the same number of decisions on both sides
// (repsSmall×len(small) == repsLarge×len(large)). Linear work has a ratio
// near 1. The median ignores a single stall.
func assertTrimScales(t *testing.T, small, large []brief.Item, render func(context.Context, brief.Result) []byte, budget time.Duration, repsLarge, trials int, limit float64) {
	t.Helper()
	if len(small) == 0 || len(large)%len(small) != 0 {
		t.Fatalf("sizes %d and %d", len(small), len(large))
	}
	repsSmall := repsLarge * (len(large) / len(small))
	trimBatch(t, small, repsSmall, render, budget)
	trimBatch(t, large, repsLarge, render, budget)
	ratios := make([]float64, trials)
	for i := range ratios {
		base := trimBatch(t, small, repsSmall, render, budget)
		if base <= 0 {
			t.Fatalf("baseline trim of %d decisions took %s", len(small), base)
		}
		ratios[i] = float64(trimBatch(t, large, repsLarge, render, budget)) / float64(base)
	}
	sort.Float64s(ratios)
	median := ratios[len(ratios)/2]
	if median > limit {
		t.Fatalf("equal-work trim ratio %.2f (median of %v); linear is about 1, quadratic is about %d, limit %.1f",
			median, ratios, len(large)/len(small), limit)
	}
	t.Logf("equal-work trim ratio %.2f (median of %d, limit %.1f)", median, trials, limit)
}

func lockedConstraints(n int) []brief.Item {
	statement := strings.Repeat("s", 80)
	items := make([]brief.Item, n)
	for i := range items {
		items[i] = brief.Item{
			ID: fmt.Sprintf("id-%d", i), Kind: brief.KindConstraint,
			Statement: statement, Status: "decision", DecidedBy: "user", Locked: true,
		}
	}
	return items
}

func trimBatch(t *testing.T, items []brief.Item, reps int, render func(context.Context, brief.Result) []byte, budget time.Duration) time.Duration {
	t.Helper()
	var total time.Duration
	for range reps {
		total += trimOnce(t, items, render, budget)
	}
	return total
}

func TestTrimPanicIsReportedToTheCaller(t *testing.T) {
	o := runTrim(t, lockedConstraints(2), func(context.Context, brief.Result) []byte {
		panic("trim boom")
	}, time.Second)
	if !o.panicked {
		t.Fatal("panic was not returned")
	}
	if fmt.Sprint(o.panicVal) != "trim boom" {
		t.Fatalf("panic %v", o.panicVal)
	}
	if !bytes.Contains(o.stack, []byte("TestTrimPanicIsReportedToTheCaller")) {
		t.Fatalf("stack %s", o.stack)
	}
	if o.timedOut {
		t.Fatal("timed out")
	}
}

func TestTrimTimeoutReturnsWhileRenderIsBlocked(t *testing.T) {
	started := time.Now()
	o := runTrim(t, lockedConstraints(2), func(ctx context.Context, _ brief.Result) []byte {
		<-ctx.Done()
		return []byte("{}\n")
	}, 100*time.Millisecond)
	elapsed := time.Since(started)
	if !o.timedOut || o.panicked {
		t.Fatalf("timedOut %v panicked %v %v", o.timedOut, o.panicked, o.panicVal)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("waited %s for a 100ms budget", elapsed)
	}
}

func TestTrimContextCancelBeforeStart(t *testing.T) {
	items := lockedConstraints(3)
	render := func(context.Context, brief.Result) []byte {
		t.Fatal("render called")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := brief.TrimContext(ctx, items, len(items), 1<<20, render)
	if !errors.Is(err, context.Canceled) || !zeroResult(got) {
		t.Fatalf("err %v result %+v", err, got)
	}
	deadline, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	got, err = brief.TrimContext(deadline, items, len(items), 1<<20, render)
	if !errors.Is(err, context.DeadlineExceeded) || !zeroResult(got) {
		t.Fatalf("err %v result %+v", err, got)
	}
}

func TestTrimContextCancelMidTrim(t *testing.T) {
	t.Run("locked", func(t *testing.T) {
		cancelMidTrim(t, lockedConstraints(40), 20, 1<<30, true)
	})
	t.Run("unlocked", func(t *testing.T) {
		items := lockedConstraints(40)
		for i := range items {
			items[i].Locked = false
			items[i].Kind = brief.KindBlocked
		}
		cancelMidTrim(t, items, 8, 1<<30, true)
	})
	t.Run("item cap", func(t *testing.T) {
		cancelMidTrim(t, lockedConstraints(40), 15, -1, false)
	})
}

// cancelMidTrim arms a context that returns context.Canceled from Err after
// limit polls. limit is below the item count, so a trim that walks the
// items notices it before the result is built. armInRender is false when
// the byte cap is off, because that path does not call render.
func cancelMidTrim(t *testing.T, items []brief.Item, limit, maxBytes int, armInRender bool) {
	t.Helper()
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := &stopAfter{Context: parent, cancel: cancel, limit: limit, arm: !armInRender}
	before := append([]brief.Item(nil), items...)
	renders := 0
	got, err := brief.TrimContext(stop, items, len(items), maxBytes, func(context.Context, brief.Result) []byte {
		renders++
		stop.arm = true
		return []byte("{}\n")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v polls %d renders %d", err, stop.polls, renders)
	}
	if stop.polls <= 0 || stop.polls > limit {
		t.Fatalf("polls %d limit %d", stop.polls, limit)
	}
	if (armInRender && renders != 1) || (!armInRender && renders != 0) {
		t.Fatalf("renders %d", renders)
	}
	if !zeroResult(got) {
		t.Fatalf("partial %+v", got)
	}
	if !reflect.DeepEqual(items, before) {
		t.Fatal("items mutated")
	}
}

func TestTrimContextCancelWhileRenderBlocked(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	type outcome struct {
		err error
	}
	finished := make(chan outcome, 1)
	go func() {
		_, err := brief.TrimContext(ctx, lockedConstraints(2), 2, 1<<20, func(ctx context.Context, _ brief.Result) []byte {
			close(entered)
			<-ctx.Done()
			return []byte("{}\n")
		})
		finished <- outcome{err: err}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("render was not entered")
	}
	started := time.Now()
	cancel()
	select {
	case got := <-finished:
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("trim goroutine ran %s after cancel", elapsed)
		}
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("err %v", got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("trim goroutine still running after cancel")
	}
}

func TestTrimContextMatchesTrim(t *testing.T) {
	items := make([]brief.Item, 8)
	for i := range items {
		items[i] = brief.Item{
			ID: fmt.Sprintf("n%d", i), Kind: brief.KindConstraint,
			Statement: strings.Repeat("x", 180), Status: "decision",
			DecidedBy: "user", Locked: i%2 == 0,
		}
	}
	text := func(r brief.Result) []byte { return []byte(brief.FormatText(r)) }
	js := func(r brief.Result) []byte { return brief.JSONBytes(r) }
	renders := []struct {
		name string
		fn   func(brief.Result) []byte
	}{
		{name: "text", fn: text},
		{name: "json", fn: js},
		{name: "nil"},
	}
	bounds := []struct{ items, bytes int }{
		{15, -1},
		{2, -1},
		{0, -1},
		{15, 2048},
		{15, 120},
		{15, 1},
		{-1, 500},
		{len(items), 1 << 30},
	}
	live, stop := context.WithCancel(context.Background())
	defer stop()
	contexts := []context.Context{nil, context.Background(), live}
	for _, render := range renders {
		for _, bound := range bounds {
			for _, ctx := range contexts {
				want := brief.Trim(items, bound.items, bound.bytes, render.fn)
				var withCtx func(context.Context, brief.Result) []byte
				if render.fn != nil {
					withCtx = func(_ context.Context, r brief.Result) []byte { return render.fn(r) }
				}
				got, err := brief.TrimContext(ctx, items, bound.items, bound.bytes, withCtx)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("render %s caps %d %d ctx %v err %v\ngot  %+v\nwant %+v", render.name, bound.items, bound.bytes, ctx, err, got, want)
				}
			}
		}
	}
	empty, err := brief.TrimContext(context.Background(), nil, 15, -1, nil)
	if err != nil || !reflect.DeepEqual(empty, brief.Trim(nil, 15, -1, nil)) {
		t.Fatalf("empty err %v %+v", err, empty)
	}
}

func zeroResult(r brief.Result) bool {
	return r.Items == nil && r.Omitted == 0 && r.OmittedLocked == 0
}

// stopAfter returns context.Canceled from Err once arm is set and Err has
// been called limit times. Trim polls Err while it walks items.
type stopAfter struct {
	context.Context
	cancel context.CancelFunc
	arm    bool
	limit  int
	polls  int
}

func (s *stopAfter) Err() error {
	if err := s.Context.Err(); err != nil {
		return err
	}
	if !s.arm {
		return nil
	}
	s.polls++
	if s.polls >= s.limit {
		s.cancel()
		return context.Canceled
	}
	return nil
}

func trimOnce(t *testing.T, items []brief.Item, render func(context.Context, brief.Result) []byte, budget time.Duration) time.Duration {
	t.Helper()
	o := runTrim(t, items, render, budget)
	if o.panicked {
		t.Fatalf("trim panicked: %v\n%s", o.panicVal, o.stack)
	}
	if o.timedOut {
		t.Fatalf("trim of %d decisions exceeded %s", len(items), budget)
	}
	if o.err != nil {
		t.Fatalf("trim: %v", o.err)
	}
	if o.got.Omitted != 0 || len(o.got.Items) != len(items) {
		t.Fatalf("omitted %d kept %d", o.got.Omitted, len(o.got.Items))
	}
	if o.elapsed > budget {
		t.Fatalf("trim of %d decisions took %s, budget %s", len(items), o.elapsed, budget)
	}
	return o.elapsed
}

// trimRun is the result of one Trim call watched from the test goroutine.
// A panic in Trim is returned here; the Trim goroutine does not call t.
type trimRun struct {
	got      brief.Result
	elapsed  time.Duration
	err      error
	panicked bool
	panicVal any
	stack    []byte
	timedOut bool
}

// trimExitGrace is how long runTrim waits for the Trim goroutine after the
// call should have returned. Cancellation unblocks a render that waits on
// the context, so this is a leak check rather than the trim budget.
const trimExitGrace = 2 * time.Second

// runTrim runs TrimContext in another goroutine. The context is cancelled
// when budget elapses, and the goroutine must then return. The goroutine
// does not call t. Its result is sent on ch.
func runTrim(t *testing.T, items []brief.Item, render func(context.Context, brief.Result) []byte, budget time.Duration) trimRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	// Buffered so a call that finishes as the budget elapses does not
	// block forever trying to deliver a result nobody is reading.
	ch := make(chan trimRun, 1)
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil {
				ch <- trimRun{panicked: true, panicVal: p, stack: debug.Stack()}
			}
		}()
		start := time.Now()
		got, err := brief.TrimContext(ctx, items, len(items), 1<<30, render)
		ch <- trimRun{got: got, elapsed: time.Since(start), err: err}
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case o := <-ch:
		waitTrimExit(t, done)
		return o
	case <-timer.C:
		cancel()
		waitTrimExit(t, done)
		return trimRun{timedOut: true}
	}
}

func waitTrimExit(t *testing.T, done <-chan struct{}) {
	t.Helper()
	timer := time.NewTimer(trimExitGrace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Fatalf("Trim goroutine still running %s after it should have returned", trimExitGrace)
	}
}

func TestJSONItemCostMatchesTheDocument(t *testing.T) {
	items := []brief.Item{
		{ID: "dont-push", Kind: brief.KindConstraint, Statement: "Do not push.", Status: "decision", DecidedBy: "user", Locked: true},
		{ID: "ship-it", Kind: brief.KindBlocked, Statement: "Push now.", Status: "decision", DecidedBy: "agent"},
	}
	doc := brief.JSONBytes(brief.Result{Items: items, Omitted: 3})
	// The rendered document must fit in the single-pass estimate.
	render := func(r brief.Result) []byte { return brief.JSONBytes(r) }
	got := brief.Trim(items, 15, len(doc), render)
	if got.Omitted != 0 || len(got.Items) != 2 {
		t.Fatalf("estimate too high, dropped items: %+v\n%s", got, doc)
	}
}

func TestWriteJSONEmptyIsAnArray(t *testing.T) {
	var buf bytes.Buffer
	if err := brief.WriteJSON(&buf, brief.Result{}); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "{\n  \"items\": [],\n  \"omitted\": 0,\n  \"omitted_locked\": 0\n}\n" {
		t.Fatalf("%q", buf.String())
	}
}

func rec(id, status, by, effective, statement string) decision.Record {
	return decision.Record{
		ID:              id,
		Statement:       statement,
		Status:          status,
		DecidedBy:       by,
		EffectiveStatus: effective,
	}
}

func edge(relation, from, to string) decision.Edge {
	return decision.Edge{
		Relation: relation,
		From:     decision.Endpoint{Kind: decision.KindDecision, Ref: from},
		To:       decision.Endpoint{Kind: decision.KindDecision, Ref: to},
	}
}

func ids(items []brief.Item) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.Kind + ":" + item.ID
	}
	return out
}
