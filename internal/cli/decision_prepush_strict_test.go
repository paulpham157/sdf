package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

func TestPrePushStrictBlockTrailerUnseenAndLegacyFlag(t *testing.T) {
	dir := gitRepo(t)
	db := t.TempDir() + "/decisions.sqlite"
	addDecision(t, db, "live", "Ship the columns.", "decision")
	addDecision(t, db, "old-idea", "Dropped.", "decision")
	code, _, stderr := runSDF("decision", "retract", "--db", db, "--id", "old-idea", "--reason", "replaced")
	if code != 0 {
		t.Fatal(stderr)
	}
	root := commitFile(t, dir, "README.md", "hi\n", "root")

	forged := commitEmpty(t, dir, "claim", "--trailer", "SDF-Decision: live")
	withPrePushStdin(t, pushLine(forged, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+forged) || !strings.Contains(stderr, "not covered in block mode") || !strings.Contains(stderr, "which is a claim") {
		t.Fatalf("forged trailer block: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(forged, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "warn")
	if code != 0 || !strings.Contains(stderr, "trailer claim") || strings.Contains(stderr, "not covered") {
		t.Fatalf("forged trailer warn: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(forged, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "block", "--trust-trailers")
	if code != 0 || !strings.Contains(stderr, "trailer claim") || strings.Contains(stderr, "not covered") {
		t.Fatalf("trust-trailers: exit %d\n%s", code, stderr)
	}

	unseen := commitEmpty(t, dir, "never seen")
	withPrePushStdin(t, pushLine(unseen, forged))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+unseen) {
		t.Fatalf("unseen block: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(unseen, forged))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "warn")
	if code != 0 || strings.Contains(stderr, unseen) {
		t.Fatalf("unseen warn judged the commit: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(unseen, forged))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "block", "--trust-trailers")
	if code != 0 || strings.Contains(stderr, unseen) {
		t.Fatalf("trust-trailers fail-open: exit %d\n%s", code, stderr)
	}

	missing := commitEmpty(t, dir, "missing id", "--trailer", "SDF-Decision: not-a-decision")
	withPrePushStdin(t, pushLine(missing, unseen))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+missing) || !strings.Contains(stderr, "not-a-decision") {
		t.Fatalf("unknown trailer: exit %d\n%s", code, stderr)
	}
	retracted := commitEmpty(t, dir, "retracted id", "--trailer", "SDF-Decision: old-idea")
	withPrePushStdin(t, pushLine(retracted, missing))
	code, _, stderr = runSDF("decision", "pre-push", "--db", db, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+retracted) || !strings.Contains(stderr, "old-idea is retracted") {
		t.Fatalf("retracted trailer: exit %d\n%s", code, stderr)
	}
}

func TestPrePushStrictBlockEdgesSessionsDeleteMergeAndMultiRef(t *testing.T) {
	dir := gitRepo(t)
	dbPath := t.TempDir() + "/decisions.sqlite"
	addDecision(t, dbPath, "live", "Ship the columns.", "decision")
	root := commitFile(t, dir, "README.md", "hi\n", "root")

	verified := commitFile(t, dir, "a.go", "package a\n", "verified")
	linkCommit(t, dbPath, verified, "live", boolPtr(true), decision.ExistsSourceManual)
	withPrePushStdin(t, pushLine(verified, root))
	code, _, stderr := runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 0 || !strings.Contains(stderr, "exists=true") || strings.Contains(stderr, "not covered") {
		t.Fatalf("exists=true: exit %d\n%s", code, stderr)
	}

	manual := commitFile(t, dir, "b.go", "package b\n", "manual")
	linkCommit(t, dbPath, manual, "live", nil, "")
	recordCommit(t, dbPath, manual)
	withPrePushStdin(t, pushLine(manual, verified))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+manual) {
		t.Fatalf("manual link: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(manual, verified))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block", "--trust-trailers")
	if code != 0 || strings.Contains(stderr, "implement no decision") {
		t.Fatalf("trust-trailers manual link: exit %d\n%s", code, stderr)
	}

	unverified := commitFile(t, dir, "c.go", "package c\n", "unverified")
	linkCommit(t, dbPath, unverified, "live", boolPtr(false), decision.ExistsSourceAuto)
	insertCommitEvent(t, dbPath, unverified, "forged-session")
	withPrePushStdin(t, pushLine(unverified, manual))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+unverified) {
		t.Fatalf("exists=false forged session: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(unverified, manual))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block", "--trust-trailers")
	if code != 0 || !strings.Contains(stderr, "stored decision link") {
		t.Fatalf("trust-trailers exists=false: exit %d\n%s", code, stderr)
	}

	real := commitFile(t, dir, "d.go", "package d\n", "real session")
	insertRealSessionCommit(t, dbPath, real, "real-session")
	withPrePushStdin(t, pushLine(real, unverified))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 0 || !strings.Contains(stderr, "real session") || strings.Contains(stderr, "commit:"+real) {
		t.Fatalf("real session: exit %d\n%s", code, stderr)
	}

	withPrePushStdin(t, pushLine(zeroSHA(), real))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 0 || stderr != "" {
		t.Fatalf("delete: exit %d\n%s", code, stderr)
	}

	gitAt(t, dir, "checkout", "-q", "-b", "side", root)
	other := commitFile(t, dir, "e.go", "package e\n", "other ref")
	gitAt(t, dir, "checkout", "-q", "main")
	lines := pushLine(verified, root) + "refs/heads/other " + other + " refs/heads/other " + root + "\n"
	withPrePushStdin(t, lines)
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+other) || strings.Contains(stderr, "commit:"+verified) {
		t.Fatalf("multi-ref: exit %d\n%s", code, stderr)
	}

	gitAt(t, dir, "checkout", "-q", "-b", "feature", root)
	feature := commitFile(t, dir, "f.go", "package f\n", "feature")
	gitAt(t, dir, "checkout", "-q", "main")
	gitAt(t, dir, "merge", "-q", "--no-ff", "-m", "merge feature", "feature")
	merge := gitAt(t, dir, "rev-parse", "HEAD")
	withPrePushStdin(t, pushLine(merge, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+feature) || strings.Contains(stderr, merge) {
		t.Fatalf("merge: exit %d\n%s", code, stderr)
	}
}

func TestPrePushTrustTrailersTakesNoValue(t *testing.T) {
	code, _, stderr := runSDF("decision", "pre-push", "--trust-trailers=yes")
	if code != 2 || !strings.Contains(stderr, "--trust-trailers does not take a value") {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
}

func commitEmpty(t *testing.T, dir, message string, extra ...string) string {
	t.Helper()
	gitAt(t, dir, append([]string{"commit", "-q", "--allow-empty", "-m", message}, extra...)...)
	return gitAt(t, dir, "rev-parse", "HEAD")
}

func boolPtr(v bool) *bool { return &v }

func linkCommit(t *testing.T, dbPath, sha, id string, exists *bool, source string) {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := decision.Link(db, decision.EdgeInput{
		Relation:     decision.RelImplements,
		From:         decision.Endpoint{Kind: decision.KindCommit, Ref: sha},
		To:           decision.Endpoint{Kind: decision.KindDecision, Ref: id},
		Exists:       []string{sha},
		CommitExists: exists,
		ExistsSource: source,
	}); err != nil {
		t.Fatal(err)
	}
}

func insertCommitEvent(t *testing.T, dbPath, sha, session string) {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rec := record.Record{
		Signal:     "logs",
		Name:       record.Str("sdf.git.commit"),
		Attributes: map[string]any{"vcs.ref.head.revision": sha, "event.name": "sdf.git.commit"},
		Resource:   map[string]any{},
	}
	if session != "" {
		rec.SessionID = record.Str(session)
	}
	if _, err := db.Insert([]record.Record{rec}); err != nil {
		t.Fatal(err)
	}
}

func insertRealSessionCommit(t *testing.T, dbPath, sha, session string) {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Insert([]record.Record{
		{
			Signal:     "logs",
			Name:       record.Str("sdf.session.open"),
			SessionID:  record.Str(session),
			Attributes: map[string]any{"session.id": session},
			Resource:   map[string]any{},
		},
		{
			Signal:     "logs",
			Name:       record.Str("sdf.git.commit"),
			SessionID:  record.Str(session),
			Attributes: map[string]any{"vcs.ref.head.revision": sha, "event.name": "sdf.git.commit"},
			Resource:   map[string]any{},
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPrePushDecisionLinkUnblocksStrictBlock(t *testing.T) {
	dir := gitRepo(t)
	dbPath := filepath.Join(t.TempDir(), "decisions.sqlite")
	addDecision(t, dbPath, "live", "Ship the columns.", "decision")
	root := commitFile(t, dir, "README.md", "hi\n", "root")
	sha := commitFile(t, dir, "a.go", "package a\n", "work")

	withPrePushStdin(t, pushLine(sha, root))
	code, _, stderr := runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+sha) || !strings.Contains(stderr, "link it:") || !strings.Contains(stderr, "Push blocked") {
		t.Fatalf("before link: exit %d\n%s", code, stderr)
	}

	code, _, stderr = runSDF("decision", "link", "--db", dbPath, "--relation", "implements",
		"--from", "commit:"+sha, "--to", "decision:live")
	if code != 0 {
		t.Fatalf("link: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(sha, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 0 || !strings.Contains(stderr, "exists=true") || strings.Contains(stderr, "not covered") || strings.Contains(stderr, "commit:"+sha) {
		t.Fatalf("after link: exit %d\n%s", code, stderr)
	}

	auto := commitFile(t, dir, "b.go", "package b\n", "auto")
	linkCommit(t, dbPath, auto, "live", boolPtr(true), decision.ExistsSourceAuto)
	withPrePushStdin(t, pushLine(auto, sha))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "commit:"+auto) || strings.Contains(stderr, "commit:"+sha) {
		t.Fatalf("auto edge: exit %d\n%s", code, stderr)
	}
	code, _, stderr = runSDF("decision", "link", "--db", dbPath, "--relation", "implements",
		"--from", "commit:"+auto, "--to", "decision:live")
	if code != 0 {
		t.Fatalf("upgrade: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(auto, sha))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 0 || strings.Contains(stderr, "not covered") || strings.Contains(stderr, "commit:"+auto) {
		t.Fatalf("after upgrade: exit %d\n%s", code, stderr)
	}
}

func TestPrePushStrictBlockFailsClosed(t *testing.T) {
	dir := gitRepo(t)
	root := commitFile(t, dir, "README.md", "hi\n", "root")
	sha := commitFile(t, dir, "a.go", "package a\n", "work")
	missing := filepath.Join(t.TempDir(), "missing.sqlite")

	withPrePushStdin(t, pushLine(sha, root))
	code, _, stderr := runSDF("decision", "pre-push", "--db", missing, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "no SDF store at") || !strings.Contains(stderr, "Push blocked") || strings.Contains(stderr, "The push continues") {
		t.Fatalf("missing db block: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(sha, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", missing, "--remote", "origin", "--mode", "warn")
	if code != 0 || !strings.Contains(stderr, "pre-push decision check skipped: no SDF store at") || !strings.Contains(stderr, "The push continues") {
		t.Fatalf("missing db warn: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(sha, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", missing, "--remote", "origin", "--mode", "block", "--trust-trailers")
	if code != 0 || !strings.Contains(stderr, "The push continues") || strings.Contains(stderr, "Push blocked") {
		t.Fatalf("missing db trust-trailers: exit %d\n%s", code, stderr)
	}

	corrupt := filepath.Join(t.TempDir(), "corrupt.sqlite")
	if err := os.WriteFile(corrupt, []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	withPrePushStdin(t, pushLine(sha, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", corrupt, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "Push blocked") || strings.Contains(stderr, "The push continues") || strings.Contains(stderr, "decision check skipped") {
		t.Fatalf("corrupt db block: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(sha, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", corrupt, "--remote", "origin", "--mode", "warn")
	if code != 0 || !strings.Contains(stderr, "pre-push decision check skipped") || !strings.Contains(stderr, "The push continues") {
		t.Fatalf("corrupt db warn: exit %d\n%s", code, stderr)
	}

	prev := prePushMaxCommits
	prePushMaxCommits = 1
	t.Cleanup(func() { prePushMaxCommits = prev })
	dbPath := filepath.Join(t.TempDir(), "decisions.sqlite")
	addDecision(t, dbPath, "live", "Ship the columns.", "decision")
	older := sha
	newest := commitFile(t, dir, "b.go", "package b\n", "newest")
	code, _, stderr = runSDF("decision", "link", "--db", dbPath, "--relation", "implements",
		"--from", "commit:"+newest, "--to", "decision:live")
	if code != 0 {
		t.Fatalf("link newest: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(newest, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block")
	if code != 1 || !strings.Contains(stderr, "only the newest 1") || !strings.Contains(stderr, "Push blocked") || strings.Contains(stderr, "commit:"+older) {
		t.Fatalf("truncated block: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(newest, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "warn")
	if code != 0 || !strings.Contains(stderr, "only the newest 1") || strings.Contains(stderr, "Push blocked") {
		t.Fatalf("truncated warn: exit %d\n%s", code, stderr)
	}
	withPrePushStdin(t, pushLine(newest, root))
	code, _, stderr = runSDF("decision", "pre-push", "--db", dbPath, "--remote", "origin", "--mode", "block", "--trust-trailers")
	if code != 0 || !strings.Contains(stderr, "only the newest 1") || strings.Contains(stderr, "Push blocked") {
		t.Fatalf("truncated trust-trailers: exit %d\n%s", code, stderr)
	}
}
