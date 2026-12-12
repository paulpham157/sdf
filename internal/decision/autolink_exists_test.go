package decision_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

const forgedSHA = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

func TestAutoLinkExistsFailsClosed(t *testing.T) {
	repoA, shaA := emptyRepo(t)
	repoB, shaB := emptyRepo(t)
	if shaA == shaB {
		t.Fatal("two empty commits hashed the same")
	}
	db := openDB(t)
	if _, err := decision.Add(db, decision.RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.", Status: decision.StatusDecision,
	}); err != nil {
		t.Fatal(err)
	}

	// A fabricated id in a real checkout does not get exists.
	log := linkCommitEvent(t, db, forgedSHA, repoA, "use-sqlite")
	if strings.Contains(log, "fatal:") || strings.Contains(log, repoA) {
		t.Fatalf("exists check leaked into the log: %s", log)
	}
	assertExists(t, db, forgedSHA, false)

	// The same object in the checkout the event names does.
	linkCommitEvent(t, db, shaA, repoA, "use-sqlite")
	assertExists(t, db, shaA, true)

	// shaB is a commit in repoB. The event's checkout is repoA, so exists
	// stays false. The same id is a commit object when asked in repoB.
	if err := decision.CommitExists(repoB, shaB); err != nil {
		t.Fatal(err)
	}
	linkCommitEvent(t, db, shaB, repoA, "use-sqlite")
	assertExists(t, db, shaB, false)

	// A deleted checkout fails closed and does not panic.
	gone := filepath.Join(t.TempDir(), "deleted-checkout")
	const missingCheckoutSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	log = linkCommitEvent(t, db, missingCheckoutSHA, gone, "use-sqlite")
	if strings.Contains(log, "fatal:") || strings.Contains(log, "checkout does not exist") {
		t.Fatalf("deleted checkout leaked: %s", log)
	}
	assertExists(t, db, missingCheckoutSHA, false)

	// No checkout path at all is the same closed failure.
	const noRepoSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	linkCommitEvent(t, db, noRepoSHA, "", "use-sqlite")
	assertExists(t, db, noRepoSHA, false)

	// A path that is not a directory.
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	const fileCheckoutSHA = "cccccccccccccccccccccccccccccccccccccccc"
	linkCommitEvent(t, db, fileCheckoutSHA, file, "use-sqlite")
	assertExists(t, db, fileCheckoutSHA, false)

	// A checkout that looks like a git flag is not passed to a shell and
	// does not get exists.
	const dashCheckoutSHA = "dddddddddddddddddddddddddddddddddddddddd"
	linkCommitEvent(t, db, dashCheckoutSHA, "--upload-pack=evil", "use-sqlite")
	assertExists(t, db, dashCheckoutSHA, false)

	// Shell metacharacters in the checkout path are one git -C argument.
	// The directory exists, so the check reaches git instead of stopping
	// at a missing path. A shell would run touch and create the marker.
	parent := t.TempDir()
	const marker = "sdf-pwned-408"
	evilDir := filepath.Join(parent, "ok; touch "+marker)
	if err := os.Mkdir(evilDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(marker) })
	const injectSHA = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	linkCommitEvent(t, db, injectSHA, evilDir, "use-sqlite")
	assertExists(t, db, injectSHA, false)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("checkout path was executed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, marker)); !os.IsNotExist(err) {
		t.Fatalf("checkout path was executed beside the checkout: %v", err)
	}

	// A 7-character abbreviation of a real commit is not stored as exists,
	// and it is not expanded into an edge.
	short := shaA[:7]
	before := commitEdgeCount(t, db)
	linkCommitEvent(t, db, short, repoA, "use-sqlite")
	if commitEdgeCount(t, db) != before {
		t.Fatal("abbreviated SHA created an implements edge")
	}
	if err := decision.CommitExists(repoA, short); err == nil {
		t.Fatal("CommitExists accepted a 7-character abbreviation")
	}

	// A manual link does not record exists, and audit does not call it unverified.
	const manualSHA = "ffffffffffffffffffffffffffffffffffffffff"
	if _, err := db.Insert([]record.Record{{
		Signal: "logs", Name: record.Str("sdf.git.commit"),
		Attributes: map[string]any{"vcs.ref.head.revision": manualSHA},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Link(db, decision.EdgeInput{
		Relation: decision.RelImplements,
		From:     decision.Endpoint{Kind: decision.KindCommit, Ref: manualSHA},
		To:       decision.Endpoint{Kind: decision.KindDecision, Ref: "use-sqlite"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := existsFlag(t, db, manualSHA); got != nil {
		t.Fatalf("manual link recorded exists=%v", *got)
	}

	report, err := decision.Audit(db, decision.AuditOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range report.Findings.UnverifiedEdges {
		if e.Exists {
			t.Fatalf("unverified finding has exists=true: %+v", e)
		}
		if e.From.Kind != decision.KindCommit {
			t.Fatalf("finding from %+v", e.From)
		}
		seen[e.From.Ref] = true
	}
	for _, sha := range []string{forgedSHA, shaB, missingCheckoutSHA, noRepoSHA, fileCheckoutSHA, dashCheckoutSHA, injectSHA} {
		if !seen[sha] {
			t.Fatalf("audit did not flag %s unverified: %+v", sha, report.Findings.UnverifiedEdges)
		}
	}
	if seen[shaA] || seen[manualSHA] {
		t.Fatalf("confirmed or manual edge was flagged: %+v", report.Findings.UnverifiedEdges)
	}
	var auditText bytes.Buffer
	if err := decision.WriteAuditText(&auditText, report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(auditText.String(), "Unverified edges:") || !strings.Contains(auditText.String(), "unverified (exists=false)") || !strings.Contains(auditText.String(), forgedSHA) {
		t.Fatalf("audit text:\n%s", auditText.String())
	}
	var recallText bytes.Buffer
	if err := decision.WriteProxyText(&recallText, decision.LinkRecallByProxy(report)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recallText.String(), "Unverified edges:") || !strings.Contains(recallText.String(), "unverified (exists=false)") || !strings.Contains(recallText.String(), forgedSHA) {
		t.Fatalf("recall text:\n%s", recallText.String())
	}
}

func linkCommitEvent(t *testing.T, db *store.Store, sha, repo, id string) string {
	t.Helper()
	attrs := map[string]any{
		"event.name":             "sdf.git.commit",
		"vcs.ref.head.revision":  sha,
		decision.AttrGitDecision: id,
	}
	if repo != "" {
		attrs["sdf.git.repo"] = repo
	}
	rec := record.Record{
		Signal:     "logs",
		Name:       record.Str("sdf.git.commit"),
		Attributes: attrs,
		Resource:   map[string]any{},
	}
	stored := decision.WithoutGitDecisionAttributes([]record.Record{rec})
	if _, err := db.Insert(stored); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if err := decision.AutoLinkGitCommits(db, []record.Record{rec}, &log); err != nil {
		t.Fatalf("autolink %s: %v\n%s", sha, err, log.String())
	}
	return log.String()
}

func assertExists(t *testing.T, db *store.Store, sha string, want bool) {
	t.Helper()
	got := existsFlag(t, db, sha)
	if got == nil || *got != want {
		t.Fatalf("commit %s exists=%v, want %v", sha, got, want)
	}
}

func existsFlag(t *testing.T, db *store.Store, sha string) *bool {
	t.Helper()
	g, err := decision.Load(db)
	if err != nil {
		t.Fatal(err)
	}
	var found *bool
	n := 0
	for _, e := range g.Edges {
		if e.Relation != decision.RelImplements || e.From.Kind != decision.KindCommit || e.From.Ref != sha {
			continue
		}
		n++
		found = e.Exists
	}
	if n != 1 {
		t.Fatalf("commit %s implements edges %d, want 1 (%+v)", sha, n, g.Edges)
	}
	return found
}

func commitEdgeCount(t *testing.T, db *store.Store) int {
	t.Helper()
	g, err := decision.Load(db)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range g.Edges {
		if e.Relation == decision.RelImplements && e.From.Kind == decision.KindCommit {
			n++
		}
	}
	return n
}

func emptyRepo(t *testing.T) (dir, sha string) {
	t.Helper()
	dir = t.TempDir()
	cfg := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = sdf\n\temail = sdf@example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitEnv(cfg)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", dir)
	return dir, strings.TrimSpace(run("rev-parse", "HEAD"))
}

func gitEnv(cfg string) []string {
	var env []string
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(key, "GIT_") {
			continue
		}
		env = append(env, e)
	}
	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+cfg,
		"GIT_AUTHOR_NAME=sdf",
		"GIT_AUTHOR_EMAIL=sdf@example.com",
		"GIT_COMMITTER_NAME=sdf",
		"GIT_COMMITTER_EMAIL=sdf@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
}
