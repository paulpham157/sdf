package decision

import (
	"bytes"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/store"
)

func TestStrictBlockRejectsATrailerAnUnseenCommitAndAForgedEvent(t *testing.T) {
	sha := func(c byte) string { return strings.Repeat(string(c), 40) }
	yes, no := true, false
	g := Graph{
		Decisions: []Record{
			{ID: "live", EffectiveStatus: EffectiveActive},
			{ID: "old", EffectiveStatus: EffectiveSuperseded},
			{ID: "gone", EffectiveStatus: EffectiveRetracted},
		},
		Edges: []Edge{
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('a')}, To: Endpoint{KindDecision, "live"}, Exists: &yes, ExistsSource: ExistsSourceManual},
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('b')}, To: Endpoint{KindDecision, "old"}, Exists: &yes, ExistsSource: ExistsSourceManual},
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('c')}, To: Endpoint{KindDecision, "gone"}, Exists: &yes, ExistsSource: ExistsSourceManual},
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('d')}, To: Endpoint{KindDecision, "live"}, Exists: &no, ExistsSource: ExistsSourceAuto},
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('e')}, To: Endpoint{KindDecision, "live"}},
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('n')}, To: Endpoint{KindDecision, "live"}, Exists: &yes, ExistsSource: ExistsSourceAuto},
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('p')}, To: Endpoint{KindDecision, "live"}, Exists: &yes, ExistsSource: ExistsSourceAuto},
			{Relation: RelImplements, From: Endpoint{KindCommit, sha('q')}, To: Endpoint{KindDecision, "live"}, Exists: &yes},
			{Relation: RelValidates, From: Endpoint{KindCommit, sha('a')}, To: Endpoint{KindDecision, "live"}, Exists: &yes},
		},
	}
	events := []store.CommitEvent{
		{Name: "sdf.git.commit", SHA: sha('f'), SessionID: "real-session"},
		{Name: "sdf.git.commit", SHA: sha('g'), SessionID: "forged-session"},
		{Name: "sdf.git.commit", SHA: sha('h')},
		{Name: "claude_code.tool_result", SHA: sha('i'), SessionID: "real-session"},
		{Name: "sdf.git.commit", SHA: sha('d'), SessionID: "forged-session"},
		{Name: "sdf.git.commit", SHA: sha('p'), SessionID: "real-session"},
	}
	real := map[string]bool{"real-session": true}
	commits := []PushCommit{
		{SHA: sha('a')}, // manual exists=true
		{SHA: sha('b')}, // manual exists=true, superseded still counts
		{SHA: sha('c')}, // manual exists=true, retracted
		{SHA: sha('d')}, // exists=false and a forged session
		{SHA: sha('e')}, // link with exists unset
		{SHA: sha('f')}, // hook event on a real session
		{SHA: sha('g')}, // hook event whose session is only that event
		{SHA: sha('h'), Trailers: []string{"live"}}, // sessionless event plus a trailer
		{SHA: sha('i')}, // tool result on a real session is not the hook
		{SHA: sha('j'), Trailers: []string{"live"}}, // trailer only
		{SHA: sha('k'), Trailers: []string{"nope"}}, // trailer names nothing
		{SHA: sha('m'), Trailers: []string{"gone"}}, // trailer names a retracted decision
		{SHA: sha('9')}, // never seen, no trailer
		{SHA: sha('n')}, // auto exists=true, no real session
		{SHA: sha('p')}, // auto exists=true on a real session
		{SHA: sha('q')}, // exists=true with no recorded source
	}
	r := ClassifyPushStrict(g, events, commits, real)
	if !r.Strict || r.Pushed != 16 || r.Recorded != 16 || r.Covered != 4 || len(r.Missing) != 12 {
		t.Fatalf("%+v", r)
	}
	covered := map[string]bool{sha('a'): true, sha('b'): true, sha('f'): true, sha('p'): true}
	for _, m := range r.Missing {
		if covered[m.SHA] {
			t.Fatalf("covered commit listed missing: %+v", m)
		}
	}
	bySHA := map[string]PushMissing{}
	for _, m := range r.Missing {
		bySHA[m.SHA] = m
	}
	if _, ok := bySHA[sha('a')]; ok {
		t.Fatal("exists=true was not covered")
	}
	if got := bySHA[sha('c')]; strings.Join(got.Retracted, ",") != "gone" {
		t.Fatalf("retracted exists=true %+v", got)
	}
	if got := bySHA[sha('d')]; len(got.Retracted) != 0 || len(got.Sessions) != 1 || got.Sessions[0] != "forged-session" {
		t.Fatalf("forged event %+v", got)
	}
	if _, ok := bySHA[sha('e')]; !ok {
		t.Fatal("manual link was covered")
	}
	if _, ok := bySHA[sha('f')]; ok {
		t.Fatal("real session was not covered")
	}
	if got := bySHA[sha('h')]; strings.Join(got.UntrustedTrailers, ",") != "live" {
		t.Fatalf("sessionless trailer %+v", got)
	}
	if got := bySHA[sha('j')]; strings.Join(got.UntrustedTrailers, ",") != "live" || len(got.Sessions) != 0 {
		t.Fatalf("bare trailer %+v", got)
	}
	if got := bySHA[sha('k')]; strings.Join(got.UnknownTrailers, ",") != "nope" {
		t.Fatalf("unknown trailer %+v", got)
	}
	if got := bySHA[sha('m')]; strings.Join(got.Retracted, ",") != "gone" {
		t.Fatalf("retracted trailer %+v", got)
	}
	if _, ok := bySHA[sha('9')]; !ok {
		t.Fatal("unseen commit was skipped")
	}
	if _, ok := bySHA[sha('n')]; !ok {
		t.Fatal("auto-link exists=true with no real session was covered")
	}
	if _, ok := bySHA[sha('p')]; ok {
		t.Fatal("auto-link on a real session was not covered")
	}
	if _, ok := bySHA[sha('q')]; !ok {
		t.Fatal("exists=true with no source was covered")
	}

	legacy := checkPush(g, events, []PushCommit{{SHA: sha('j'), Trailers: []string{"live"}}, {SHA: sha('9')}}, pushOpts{})
	if legacy.Strict || legacy.Pushed != 2 || legacy.Recorded != 1 || legacy.Covered != 1 || len(legacy.Missing) != 0 {
		t.Fatalf("legacy %+v", legacy)
	}

	var buf bytes.Buffer
	if err := WritePushText(&buf, r, " --db /tmp/x.sqlite", true); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	for _, want := range []string{
		"12 of 16 pushed commits are not covered in block mode",
		"commit:" + sha('j'),
		"commit:" + sha('9'),
		"commit:" + sha('n'),
		"SDF-Decision trailer names live, which is a claim and is not verified evidence",
		"SDF-Decision trailer names nope, which is not a recorded decision",
		"decision:gone is retracted",
		"no manual implements edge with exists=true",
		"link it: sdf decision link",
		"Push blocked",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "commit:"+sha('a')) || strings.Contains(text, "commit:"+sha('f')) || strings.Contains(text, "commit:"+sha('p')) {
		t.Fatalf("strict report named a covered commit:\n%s", text)
	}
}
