package store_test

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

func TestDedupKeyUsesSpanIDsEventIDOrHash(t *testing.T) {
	trace := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	span := "bbbbbbbbbbbbbbbb"
	spanRec := record.Record{
		Signal: "traces", TraceID: &trace, SpanID: &span,
		Attributes: map[string]any{"sdf.event_id": "ignored-for-spans"},
		Resource:   map[string]any{},
	}
	if got := store.DedupKey(spanRec); got != trace+":"+span {
		t.Fatalf("span key %q", got)
	}
	logRec := record.Record{
		Signal: "logs", TraceID: &trace, SpanID: &span,
		Attributes: map[string]any{"sdf.event_id": "evt-9"},
		Resource:   map[string]any{},
	}
	if got := store.DedupKey(logRec); got != "evt-9" {
		t.Fatalf("event id key %q", got)
	}
	plain := record.Record{
		Signal: "logs", Name: record.Str("claude_code.api_request"),
		Attributes: map[string]any{"b": 1, "a": "x"},
		Resource:   map[string]any{"service.name": "claude-code"},
	}
	again := plain
	again.Attributes = map[string]any{"a": "x", "b": 1}
	if store.DedupKey(plain) == "" || store.DedupKey(plain) != store.DedupKey(again) {
		t.Fatalf("hash %q %q", store.DedupKey(plain), store.DedupKey(again))
	}
	other := plain
	other.Name = record.Str("other")
	if store.DedupKey(plain) == store.DedupKey(other) {
		t.Fatal("different records hashed the same")
	}
}

func TestReplayInsertsNothingAndKeepsOrder(t *testing.T) {
	s := openIdentity(t)
	trace := "cccccccccccccccccccccccccccccccc"
	span := "dddddddddddddddd"
	first := record.Record{
		Signal: "traces", TraceID: &trace, SpanID: &span,
		Name: record.Str("first"), Attributes: map[string]any{}, Resource: map[string]any{},
	}
	n, err := s.Insert([]record.Record{first})
	if err != nil || n != 1 {
		t.Fatalf("insert %d %v", n, err)
	}
	when := int64(42)
	log := record.Record{
		Signal: "logs", Name: record.Str("note"), TimeUnixNano: &when, EventTime: &when,
		Attributes: map[string]any{"sdf.event_id": "evt-log"},
		Resource:   map[string]any{},
	}
	if n, err := s.Insert([]record.Record{log}); err != nil || n != 1 {
		t.Fatalf("log %d %v", n, err)
	}
	if n, err := s.Insert([]record.Record{first, log, first}); err != nil || n != 0 {
		t.Fatalf("replay %d %v", n, err)
	}
	rows, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID >= rows[1].ID {
		t.Fatalf("rows %+v", rows)
	}
	if rows[0].DedupKey == nil || *rows[0].DedupKey != trace+":"+span {
		t.Fatalf("span dedup %+v", rows[0].DedupKey)
	}
	if rows[1].EventTime == nil || *rows[1].EventTime != when || rows[1].DedupKey == nil || *rows[1].DedupKey != "evt-log" {
		t.Fatalf("log identity %+v", rows[1])
	}
}

func TestInsertLinkedRollsBackRecordsAndEdges(t *testing.T) {
	s := openIdentity(t)
	rec := record.Record{Signal: "logs", Name: record.Str("boom"), Attributes: map[string]any{"sdf.event_id": "evt-boom"}, Resource: map[string]any{}}
	_, err := s.InsertLinked([]record.Record{rec}, func(tx *store.Tx) error {
		edgeErr := tx.AppendDecisionEdge(store.DecisionEdge{
			Relation: "implements", FromKind: "commit", FromRef: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			ToKind: "decision", ToRef: "use-sqlite", RecordedAt: "2026-01-01T00:00:00.000000+00:00",
		}, func(store.DecisionGraph) error { return nil })
		if edgeErr != nil {
			return edgeErr
		}
		return errors.New("boom")
	})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("err %v", err)
	}
	rows, err := s.Load()
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows %v %v", rows, err)
	}
	edges, err := s.LoadDecisionEdges()
	if err != nil || len(edges) != 0 {
		t.Fatalf("edges %v %v", edges, err)
	}
}

func TestAppendDecisionEdgeInsertIsIdempotentWhenCheckAllows(t *testing.T) {
	s := openIdentity(t)
	edge := store.DecisionEdge{
		Relation: "implements", FromKind: "commit", FromRef: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ToKind: "decision", ToRef: "use-sqlite", RecordedAt: "2026-01-01T00:00:00.000000+00:00",
	}
	allow := func(store.DecisionGraph) error { return nil }
	if err := s.AppendDecisionEdge(edge, allow); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendDecisionEdge(edge, allow); err != nil {
		t.Fatal(err)
	}
	edges, err := s.LoadDecisionEdges()
	if err != nil || len(edges) != 1 {
		t.Fatalf("%v %v", edges, err)
	}
}

func TestAutoLinkInsideInsertIsAtomicAndIdempotent(t *testing.T) {
	s := openIdentity(t)
	sess := "sess-link"
	if _, err := s.Insert([]record.Record{{
		Signal: "logs", SessionID: &sess, Name: record.Str("sdf.session.open"),
		Attributes: map[string]any{}, Resource: map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Add(s, decision.RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.",
		Status: decision.StatusDecision, DecidedBy: decision.DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Link(s, decision.EdgeInput{
		Relation: decision.RelImplements,
		From:     decision.Endpoint{Kind: decision.KindSession, Ref: sess},
		To:       decision.Endpoint{Kind: decision.KindDecision, Ref: "use-sqlite"},
	}); err != nil {
		t.Fatal(err)
	}
	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	when := int64(1)
	commit := record.Record{
		Signal: "logs", SessionID: &sess, Name: record.Str("sdf.git.commit"),
		TimeUnixNano: &when,
		Attributes: map[string]any{
			"event.name":            "sdf.git.commit",
			"vcs.ref.head.revision": sha,
			"session.id":            sess,
		},
		Resource: map[string]any{"service.name": "grok-cli"},
	}
	n, err := s.InsertLinked(decision.WithoutGitDecisionAttributes([]record.Record{commit}), func(tx *store.Tx) error {
		return decision.AutoLinkGitCommitsTx(tx, []record.Record{commit}, nil)
	})
	if err != nil || n != 1 {
		t.Fatalf("link insert %d %v", n, err)
	}
	if n, err := s.InsertLinked(decision.WithoutGitDecisionAttributes([]record.Record{commit}), func(tx *store.Tx) error {
		return decision.AutoLinkGitCommitsTx(tx, []record.Record{commit}, nil)
	}); err != nil || n != 0 {
		t.Fatalf("replay %d %v", n, err)
	}
	rows, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	commits := 0
	for _, row := range rows {
		if row.Name != nil && *row.Name == "sdf.git.commit" {
			commits++
		}
	}
	if commits != 1 {
		t.Fatalf("commit rows %d of %+v", commits, rows)
	}
	g, err := decision.Load(s)
	if err != nil {
		t.Fatal(err)
	}
	nEdges := 0
	for _, e := range g.Edges {
		if e.Relation == decision.RelImplements && e.From.Kind == decision.KindCommit && e.From.Ref == sha && e.To.Ref == "use-sqlite" {
			nEdges++
		}
	}
	if nEdges != 1 {
		t.Fatalf("edges %+v", g.Edges)
	}
}

func TestOpenReadOnlyBeforeIdentityColumnsDoesNotWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`
		CREATE TABLE records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			received_at TEXT NOT NULL,
			signal TEXT NOT NULL,
			service_name TEXT,
			session_id TEXT,
			name TEXT,
			start_unix_nano INTEGER,
			end_unix_nano INTEGER,
			time_unix_nano INTEGER,
			value REAL,
			metric_unit TEXT,
			metric_temporality TEXT,
			metric_kind TEXT,
			attributes_json TEXT NOT NULL,
			resource_json TEXT NOT NULL,
			body TEXT
		);
		INSERT INTO records (received_at, signal, attributes_json, resource_json, session_id)
		VALUES ('2026-01-01T00:00:00+00:00', 'logs', '{}', '{}', 'old-a');
		INSERT INTO records (received_at, signal, attributes_json, resource_json, session_id)
		VALUES ('2026-01-01T00:00:00+00:00', 'logs', '{}', '{}', 'old-b');
	`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ro, err := store.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ro.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].DedupKey != nil || rows[0].EventTime != nil || rows[1].DedupKey != nil {
		t.Fatalf("%+v", rows)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("read-only open changed the file")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Fatalf("sidecar %s", suffix)
		}
	}

	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	trace := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	span := "ffffffffffffffff"
	rec := record.Record{
		Signal: "traces", TraceID: &trace, SpanID: &span,
		Attributes: map[string]any{}, Resource: map[string]any{},
	}
	if _, err := s.Insert([]record.Record{rec}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Insert([]record.Record{rec}); err != nil || n != 0 {
		t.Fatalf("dup %d %v", n, err)
	}
	rows, err = s.Load()
	if err != nil || len(rows) != 3 {
		t.Fatalf("%d %v", len(rows), err)
	}
	if rows[0].DedupKey != nil || rows[2].DedupKey == nil || *rows[2].DedupKey != trace+":"+span {
		t.Fatalf("keys %v %v", rows[0].DedupKey, rows[2].DedupKey)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var index string
	if err := raw.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'idx_records_dedup_key'`).Scan(&index); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains([]byte(index), []byte("WHERE dedup_key IS NOT NULL")) {
		t.Fatalf("index %s", index)
	}
}

func TestConcurrentDuplicateSpanInsertsOneRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.sqlite")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	trace := "11111111111111111111111111111111"
	span := "2222222222222222"
	rec := record.Record{
		Signal: "traces", TraceID: &trace, SpanID: &span,
		Name: record.Str("span"), Attributes: map[string]any{}, Resource: map[string]any{},
	}
	const n = 8
	var wg sync.WaitGroup
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := store.Open(path)
			if err != nil {
				errCh <- err
				return
			}
			defer w.Close()
			if _, err := w.Insert([]record.Record{rec}); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	got, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	rows, err := got.Load()
	if err != nil || len(rows) != 1 {
		t.Fatalf("%d %v", len(rows), err)
	}
}

func openIdentity(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "id.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
