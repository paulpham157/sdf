package corpus

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall/judge"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

const (
	shaNew = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secret = "sk-abcdefghijklmnopqrstuvwxyz"
)

func TestExportRedactsAndKeepsTheNewest(t *testing.T) {
	db := openDB(t)
	insertLog(t, db, "old", 1_000, "old session text")
	insertLog(t, db, "mid", 2_000, "middle text")
	insertLog(t, db, "new", 3_000, "Use WAL mode for the store. Bearer "+secret)
	if _, err := db.Insert([]record.Record{{
		Signal: "logs", SessionID: record.Str("new"), Name: record.Str("sdf.git.commit"),
		TimeUnixNano: record.Int64(3_100),
		Attributes:   map[string]any{"event.name": "sdf.git.commit", "vcs.ref.head.revision": shaNew},
		Resource:     map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Add(db, decision.RecordInput{
		ID: "use-wal", Statement: "Use WAL mode for the store.", Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Link(db, decision.EdgeInput{
		Relation: decision.RelImplements,
		From:     decision.Endpoint{Kind: decision.KindSession, Ref: "new"},
		To:       decision.Endpoint{Kind: decision.KindDecision, Ref: "use-wal"},
	}); err != nil {
		t.Fatal(err)
	}

	redacted, err := Export(db, ExportOptions{Limit: 2, Content: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(redacted) != 2 || redacted[0].SessionID != "new" || redacted[1].SessionID != "mid" {
		t.Fatalf("order %+v", ids(redacted))
	}
	// Insert redacts unless the store was opened to keep content, so the
	// flag cannot recover a body the store never held.
	if body := turnBody(redacted[0]); body != "" || strings.Contains(body, secret) {
		t.Fatalf("stored body %q", body)
	}
	raw, _ := json.Marshal(redacted)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("export leaked a token: %s", raw)
	}
	if len(redacted[0].Commits) != 1 || redacted[0].Commits[0] != shaNew {
		t.Fatalf("commits %+v", redacted[0].Commits)
	}
	if len(redacted[0].Recorded.Decisions) != 1 || redacted[0].Recorded.Decisions[0].ID != "use-wal" {
		t.Fatalf("recorded %+v", redacted[0].Recorded)
	}

	kept := openDB(t)
	kept.KeepContent(func(record.Record) bool { return true })
	insertLog(t, kept, "kept", 4_000, "Use WAL mode for the store. Bearer "+secret)
	full, err := Export(kept, ExportOptions{Content: true})
	if err != nil {
		t.Fatal(err)
	}
	body := turnBody(full[0])
	if !strings.Contains(body, "Use WAL mode for the store.") || strings.Contains(body, secret) || !strings.Contains(body, "[redacted]") {
		t.Fatalf("content body %q", body)
	}
	hidden, err := Export(kept, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if turnBody(hidden[0]) != "" || strings.Contains(turnBody(hidden[0]), "Use WAL") {
		t.Fatalf("content flag off still copied %q", turnBody(hidden[0]))
	}
}

func TestExportContentKeepsGrokPromptText(t *testing.T) {
	db := openDB(t)
	db.KeepContent(func(record.Record) bool { return true })
	const session = "grok"
	prompt := "Send Bearer tokentokentoken and key " + secret
	reply := "Use WAL mode."
	base := int64(1_000_000)
	insertAttrLog(t, db, session, base, "grok_code.user_prompt", nil, map[string]any{
		"event.name": "grok_code.user_prompt",
		"prompt":     prompt,
	})
	insertAttrLog(t, db, session, base+1, "grok_code.assistant_response", nil, map[string]any{
		"event.name": "grok_code.assistant_response",
		"response":   reply,
	})
	for i := 0; i < 60; i++ {
		insertAttrLog(t, db, session, base+2+int64(i), "grok_code.tool_decision", nil, map[string]any{
			"event.name": "grok_code.tool_decision",
		})
	}

	full, err := Export(db, ExportOptions{Content: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != 1 || full[0].SessionID != session {
		t.Fatalf("sessions %+v", ids(full))
	}
	if !full[0].Truncated {
		t.Fatal("truncated should be set when tool logs are dropped")
	}
	if len(full[0].Turns) != maxTurns {
		t.Fatalf("turns %d, want %d", len(full[0].Turns), maxTurns)
	}
	if full[0].Turns[0].Name != "grok_code.user_prompt" || full[0].Turns[1].Name != "grok_code.assistant_response" {
		t.Fatalf("oldest text turns were dropped: %+v", full[0].Turns[:2])
	}
	user := full[0].Turns[0]
	assistant := full[0].Turns[1]
	if user.Role != "user" || assistant.Role != "assistant" {
		t.Fatalf("roles %q %q", user.Role, assistant.Role)
	}
	if assistant.Body != reply {
		t.Fatalf("response %q", assistant.Body)
	}
	if !strings.Contains(user.Body, "Bearer [redacted]") || !strings.Contains(user.Body, "key [redacted]") {
		t.Fatalf("redacted prompt %q", user.Body)
	}
	if strings.Contains(user.Body, secret) || strings.Contains(user.Body, "tokentokentoken") {
		t.Fatalf("raw token in %q", user.Body)
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "tokentokentoken") {
		t.Fatalf("export leaked a token: %s", raw)
	}

	hidden, err := Export(db, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range hidden[0].Turns {
		if turn.Body != "" {
			t.Fatalf("content flag off still copied %q", turn.Body)
		}
	}
}

func TestExportContentKeepsEveryTextTurn(t *testing.T) {
	db := openDB(t)
	db.KeepContent(func(record.Record) bool { return true })
	const session = "many"
	base := int64(2_000_000)
	for i := 0; i < 41; i++ {
		insertAttrLog(t, db, session, base+int64(i), "grok_code.user_prompt", record.Str(fmt.Sprintf("line-%02d", i)), map[string]any{
			"event.name": "grok_code.user_prompt",
		})
	}
	for i := 0; i < 3; i++ {
		insertAttrLog(t, db, session, base+41+int64(i), "grok_code.tool_decision", nil, map[string]any{
			"event.name": "grok_code.tool_decision",
		})
	}

	full, err := Export(db, ExportOptions{Content: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != 1 || !full[0].Truncated {
		t.Fatalf("truncated %v sessions %+v", full[0].Truncated, ids(full))
	}
	if len(full[0].Turns) != 41 {
		t.Fatalf("turns %d", len(full[0].Turns))
	}
	for i, turn := range full[0].Turns {
		if turn.Name != "grok_code.user_prompt" || turn.Body != fmt.Sprintf("line-%02d", i) {
			t.Fatalf("turn %d %+v", i, turn)
		}
	}
}

func TestExportContentPrefersBodyAndKeepsRole(t *testing.T) {
	db := openDB(t)
	db.KeepContent(func(record.Record) bool { return true })
	const session = "prefer"
	insertAttrLog(t, db, session, 3_000_000, "with.body", record.Str("from the body"), map[string]any{
		"event.name": "with.body",
		"prompt":     "from the attribute",
	})
	insertAttrLog(t, db, session, 3_000_001, "with.role", nil, map[string]any{
		"event.name":  "with.role",
		"prompt":      "from the prompt",
		"recall.role": "system",
	})

	full, err := Export(db, ExportOptions{Content: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != 1 || len(full[0].Turns) != 2 {
		t.Fatalf("%+v", full)
	}
	body := full[0].Turns[0]
	if body.Name != "with.body" || body.Body != "from the body" || body.Role != "" {
		t.Fatalf("body turn %+v", body)
	}
	role := full[0].Turns[1]
	if role.Name != "with.role" || role.Body != "from the prompt" || role.Role != "system" {
		t.Fatalf("role turn %+v", role)
	}
}

func TestExportGrokAttributesSurviveTurnCap(t *testing.T) {
	db := openDB(t)
	db.KeepContent(func(record.Record) bool { return true })

	recs := []record.Record{
		{
			Signal: "logs", SessionID: record.Str("grok-1"), Name: record.Str("grok_code.user_prompt"),
			TimeUnixNano: record.Int64(1_000),
			Attributes: map[string]any{
				"event.name": "grok_code.user_prompt",
				"prompt":     "Keep the index clean. Bearer " + secret,
			},
			Resource: map[string]any{},
		},
		{
			Signal: "logs", SessionID: record.Str("grok-1"), Name: record.Str("grok_code.assistant_response"),
			TimeUnixNano: record.Int64(2_000),
			Attributes: map[string]any{
				"event.name": "grok_code.assistant_response",
				"response":   "I will keep the index clean.",
			},
			Resource: map[string]any{},
		},
	}
	for i := 0; i < 60; i++ {
		recs = append(recs, record.Record{
			Signal: "logs", SessionID: record.Str("grok-1"), Name: record.Str("grok_code.tool_decision"),
			TimeUnixNano: record.Int64(int64(3_000 + i)),
			Attributes:   map[string]any{"event.name": "grok_code.tool_decision"},
			Resource:     map[string]any{},
		})
	}
	if _, err := db.Insert(recs); err != nil {
		t.Fatal(err)
	}

	withContent, err := Export(db, ExportOptions{Content: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(withContent) != 1 {
		t.Fatalf("expected 1 session, got %d", len(withContent))
	}
	c := withContent[0]
	if !c.Truncated {
		t.Fatalf("expected Truncated=true when 62 logs are capped to %d", maxTurns)
	}
	if len(c.Turns) != maxTurns {
		t.Fatalf("expected %d turns, got %d", maxTurns, len(c.Turns))
	}
	if c.Turns[0].Role != "user" || !strings.Contains(c.Turns[0].Body, "Keep the index clean.") || strings.Contains(c.Turns[0].Body, secret) || !strings.Contains(c.Turns[0].Body, "[redacted]") {
		t.Fatalf("unexpected user prompt turn: %+v", c.Turns[0])
	}
	if c.Turns[1].Role != "assistant" || c.Turns[1].Body != "I will keep the index clean." {
		t.Fatalf("unexpected assistant response turn: %+v", c.Turns[1])
	}

	withoutContent, err := Export(db, ExportOptions{Content: false})
	if err != nil {
		t.Fatal(err)
	}
	if body := turnBody(withoutContent[0]); body != "" {
		t.Fatalf("expected empty bodies without --content, got %q", body)
	}
}

func TestProposeReviewAndScore(t *testing.T) {
	cas := SessionCase{
		Schema: SchemaSession, SessionID: "new", Content: true,
		Turns:   []Turn{{Name: "recall.turn", Role: "user", Body: "Use WAL mode for the store."}},
		Commits: []string{shaNew},
		Recorded: Recorded{
			Decisions: []Decision{{ID: "use-wal", Statement: "Use WAL mode for the store.", Status: "decision"}},
			Links:     []Link{{Commit: shaNew, Decision: "use-wal"}},
		},
	}
	cas.normalize()
	raw := `{"abstain":false,"reason":"The turn states the choice.","decisions":[{"id":"use-wal","statement":"Use WAL mode for the store.","status":"decision","reason":"The body says so."}],"links":[{"commit":"` + shaNew + `","decision":"use-wal","reason":"The commit is in the session."}]}`
	client := &fakeClient{raw: raw}
	dir := t.TempDir()
	cache, err := OpenCache(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Propose(context.Background(), client, cache, "openai", "test-model", cas)
	if err != nil || res.Invalid || res.Proposal.Abstain || len(res.Proposal.Decisions) != 1 {
		t.Fatalf("propose %+v err %v", res, err)
	}
	again, err := Propose(context.Background(), client, cache, "openai", "test-model", cas)
	if err != nil || !again.CacheHit || client.n != 1 {
		t.Fatalf("cache hit %v calls %d err %v", again.CacheHit, client.n, err)
	}
	file, err := BuildReview([]SessionCase{cas}, []Result{res})
	if err != nil {
		t.Fatal(err)
	}
	if file.Sessions[0].Review != "pending" || file.Sessions[0].Items[0].Review != "pending" {
		t.Fatalf("review starts pending: %+v", file.Sessions[0])
	}
	pending, err := Score(file)
	if err != nil {
		t.Fatal(err)
	}
	if pending.Reviewed != 0 || pending.Unreviewed != 1 || pending.Decisions.Recall != nil {
		t.Fatalf("pending %+v", pending)
	}
	file.Sessions[0].Review = "accept"
	for i := range file.Sessions[0].Items {
		file.Sessions[0].Items[i].Review = "accept"
	}
	scored, err := Score(file)
	if err != nil {
		t.Fatal(err)
	}
	if scored.Reviewed != 1 || scored.Decisions.Hits != 1 || scored.Decisions.Recall == nil || *scored.Decisions.Recall != 1 {
		t.Fatalf("decisions %+v", scored.Decisions)
	}
	if scored.Links.Hits != 1 || scored.Links.Precision == nil || *scored.Links.Precision != 1 {
		t.Fatalf("links %+v", scored.Links)
	}

	file.Sessions[0].Items[0].Review = "override"
	file.Sessions[0].Items[0].Override = &Label{ID: "other", Statement: "Keep the rollback journal.", Status: "decision"}
	if _, err := Score(file); err == nil || !strings.Contains(err.Error(), "use-wal") {
		t.Fatalf("link still names the replaced decision: %v", err)
	}
	file.Sessions[0].Items[1].Review = "reject"
	over, err := Score(file)
	if err != nil {
		t.Fatal(err)
	}
	if over.Decisions.Hits != 0 || over.Decisions.Labeled != 1 || over.Decisions.Recorded != 1 || over.Links.Labeled != 0 {
		t.Fatalf("override %+v links %+v", over.Decisions, over.Links)
	}

	redacted := cas
	redacted.Content = false
	redacted.Turns = []Turn{{Name: "recall.turn", Role: "user"}}
	bad, err := Propose(context.Background(), &fakeClient{raw: raw}, nil, "openai", "test-model", redacted)
	if err != nil || !bad.Invalid {
		t.Fatalf("redacted proposal should be invalid: %+v %v", bad, err)
	}
	if _, err := ParseProposal(raw+" trailing", cas); err == nil {
		t.Fatal("trailing text accepted")
	}
}

func TestWriteDirIsPrivateAndRefusesASecondWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	cas := SessionCase{Schema: SchemaSession, SessionID: "s1", Content: true, Turns: []Turn{{Body: "Use WAL mode."}}, Commits: []string{}, Recorded: Recorded{}}
	if err := WriteDir(dir, []SessionCase{cas}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "session-001.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v err %v", info, err)
	}
	got, err := ReadDir(dir)
	if err != nil || len(got) != 1 || got[0].Turns[0].Body != "Use WAL mode." {
		t.Fatalf("%+v %v", got, err)
	}
	if err := WriteDir(dir, []SessionCase{cas}); err == nil {
		t.Fatal("wrote into a non-empty directory")
	}
	text, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil || !strings.Contains(string(text), "do not commit") {
		t.Fatalf("manifest %s %v", text, err)
	}
}

type fakeClient struct {
	raw string
	n   int
}

func (f *fakeClient) Complete(context.Context, string, string) (string, error) {
	f.n++
	return f.raw, nil
}

func openDB(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "sdf-telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func insertLog(t *testing.T, db *store.Store, session string, nano int64, body string) {
	t.Helper()
	if _, err := db.Insert([]record.Record{{
		Signal: "logs", SessionID: record.Str(session), Name: record.Str("recall.turn"),
		TimeUnixNano: record.Int64(nano), Body: record.Str(body),
		Attributes: map[string]any{"event.name": "recall.turn", "recall.role": "user"},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
}

func insertAttrLog(t *testing.T, db *store.Store, session string, nano int64, name string, body *string, attrs map[string]any) {
	t.Helper()
	if _, err := db.Insert([]record.Record{{
		Signal: "logs", SessionID: record.Str(session), Name: record.Str(name),
		TimeUnixNano: record.Int64(nano), Body: body,
		Attributes: attrs,
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
}

func ids(cases []SessionCase) []string {
	var out []string
	for _, c := range cases {
		out = append(out, c.SessionID)
	}
	return out
}

func turnBody(c SessionCase) string {
	var b strings.Builder
	for _, turn := range c.Turns {
		b.WriteString(turn.Body)
	}
	return b.String()
}

var _ judge.Client = (*fakeClient)(nil)
