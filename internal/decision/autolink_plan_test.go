package decision

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

func TestCommitExistsEnvStripsOTLPToken(t *testing.T) {
	t.Setenv("SDF_OTLP_TOKEN", "secret-token")
	t.Setenv("SDF_OTLP_TOKEN_FILE", "/tmp/token")
	t.Setenv("SDF_OTLP_TOKEN_EXTRA", "also-secret")
	for _, item := range commitExistsEnv() {
		if strings.HasPrefix(item, "SDF_OTLP_TOKEN") || strings.Contains(item, "secret-token") || strings.Contains(item, "also-secret") {
			t.Fatalf("git env leaked %s", item)
		}
	}
}

func TestPlanAutoLinkSharesOneBudgetAndDoesNotReplayGit(t *testing.T) {
	old := maxCommitExistsChecks
	maxCommitExistsChecks = 1
	t.Cleanup(func() { maxCommitExistsChecks = old })
	var calls int
	restore := TestingSetRunCommitExists(func(context.Context, string, string) error {
		calls++
		return nil
	})
	t.Cleanup(restore)

	db := openPlanDB(t)
	if _, err := Add(db, RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.",
		Status: StatusDecision, DecidedBy: DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	first := planCommit("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "use-sqlite")
	second := planCommit("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "use-sqlite")
	unknown := planCommit("cccccccccccccccccccccccccccccccccccccccc", "missing-decision")
	plan, err := PlanAutoLink(db, [][]record.Record{{first}, {second, unknown}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("git calls %d, want 1", calls)
	}
	for i, rec := range []record.Record{first, second} {
		stored := WithoutGitDecisionAttributes([]record.Record{rec})
		n, err := db.InsertLinked(stored, func(tx *store.Tx) error {
			return plan.Apply(tx, i)
		})
		if err != nil || n != 1 {
			t.Fatalf("insert %d: %d %v", i, n, err)
		}
	}
	if calls != 1 {
		t.Fatalf("replay called git: %d", calls)
	}
	g, err := Load(db)
	if err != nil {
		t.Fatal(err)
	}
	var checked, unchecked int
	for _, e := range g.Edges {
		if e.Relation != RelImplements || e.From.Kind != KindCommit {
			continue
		}
		if e.ExistsUnchecked {
			unchecked++
			continue
		}
		if e.Exists != nil && *e.Exists {
			checked++
		}
	}
	if checked != 1 || unchecked != 1 {
		t.Fatalf("checked %d unchecked %d edges %+v", checked, unchecked, g.Edges)
	}
}

func TestPlanAutoLinkDoesNotHoldTheWriteLock(t *testing.T) {
	db := openPlanDB(t)
	if _, err := Add(db, RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.",
		Status: StatusDecision, DecidedBy: DecidedByUser,
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	restore := TestingSetRunCommitExists(func(ctx context.Context, _, _ string) error {
		once.Do(func() { close(started) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	t.Cleanup(func() {
		restore()
		select {
		case <-release:
		default:
			close(release)
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := PlanAutoLink(db, [][]record.Record{{planCommit("dddddddddddddddddddddddddddddddddddddddd", "use-sqlite")}}, nil)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("git did not start")
	}
	loaded := make(chan error, 1)
	go func() {
		_, err := db.LoadDecisions()
		loaded <- err
	}()
	select {
	case err := <-loaded:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("LoadDecisions blocked while git was stalled")
	}
	raw, err := sql.Open("sqlite", db.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("PRAGMA busy_timeout=500"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := raw.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("second connection could not take the write lock: %v", err)
	}
	_, _ = raw.Exec("ROLLBACK")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func planCommit(sha, id string) record.Record {
	return record.Record{
		Signal: "logs",
		Name:   record.Str("sdf.git.commit"),
		Attributes: map[string]any{
			"event.name":            "sdf.git.commit",
			"vcs.ref.head.revision": sha,
			"sdf.git.repo":          "/tmp/sdf-plan-checkout",
			"sdf.git.decision":      id,
		},
		Resource: map[string]any{},
	}
}

func openPlanDB(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
