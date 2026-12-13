package decision

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

func TestCommitExistsRejectsNonCommitsAndHEAD(t *testing.T) {
	dir, g := testRepo(t)
	commit := strings.TrimSpace(g("rev-parse", "HEAD"))
	tree := strings.TrimSpace(g("rev-parse", "HEAD^{tree}"))
	blob := hashObject(t, dir, "hello\n")
	g("tag", "-a", "v1", "-m", "annotated")
	tag := strings.TrimSpace(g("rev-parse", "v1^{tag}"))
	if tag == commit || tree == commit || blob == commit {
		t.Fatalf("objects collided commit=%s tree=%s blob=%s tag=%s", commit, tree, blob, tag)
	}
	for _, sha := range []string{tree, blob, tag, "HEAD", "head", commit[:7]} {
		if err := CommitExists(dir, sha); err == nil {
			t.Fatalf("CommitExists accepted %s", sha)
		}
	}
	if err := CommitExists(dir, commit); err != nil {
		t.Fatal(err)
	}
}

func TestCommitExistsGitInvocationIsHardened(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir, g := testRepo(t)
	sha := strings.TrimSpace(g("rev-parse", "HEAD"))

	bin := t.TempDir()
	logPath := filepath.Join(bin, "args")
	wrapper := filepath.Join(bin, "git")
	script := "#!/bin/sh\n{\nprintf '%s\\n' \"$@\"\nprintf 'ENV %s\\n' \"$GIT_NO_LAZY_FETCH\"\nprintf '\\n'\n} >> \"$GIT_ARG_LOG\"\nexec \"$GIT_REAL\" \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ARG_LOG", logPath)
	t.Setenv("GIT_REAL", real)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := CommitExists(dir, "HEAD"); err == nil {
		t.Fatal("HEAD was accepted")
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatal("HEAD reached git")
	}
	if err := CommitExists(dir, sha); err != nil {
		t.Fatal(err)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(logged)
	for _, want := range []string{
		"-c\nprotocol.allow=never\n",
		"-c\ncore.fsmonitor=false\n",
		"-c\ncore.hooksPath=/dev/null\n",
		"ENV 1\n",
	} {
		if strings.Count(text, want) < 2 {
			t.Fatalf("git args missing %q on both invocations:\n%s", want, text)
		}
	}
}

func TestCommitExistsIgnoresPartialCloneSSHCommand(t *testing.T) {
	dir, g := testRepo(t)
	marker := filepath.Join(dir, "pwned")
	script := filepath.Join(dir, "ssh-hook")
	body := "#!/bin/sh\ntouch " + marker + "\nexit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	g("config", "core.sshCommand", script)
	g("config", "extensions.partialClone", "origin")
	g("config", "remote.origin.url", "git@127.0.0.1:no/such.git")
	g("config", "remote.origin.promisor", "true")
	g("config", "remote.origin.partialclonefilter", "blob:none")

	err := CommitExists(dir, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err == nil {
		t.Fatal("missing object was confirmed")
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("core.sshCommand ran: %v", statErr)
	}
}

func TestAutoLinkUpgradesUnverifiedAndDoesNotDowngrade(t *testing.T) {
	dir, g := testRepo(t)
	sha := strings.TrimSpace(g("rev-parse", "HEAD"))
	db := openDecisionDB(t)
	if _, err := Add(db, RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.", Status: StatusDecision,
	}); err != nil {
		t.Fatal(err)
	}

	gone := filepath.Join(t.TempDir(), "missing-checkout")
	postCommit(t, db, sha, gone, "use-sqlite")
	if flag := edgeExists(t, db, sha, "use-sqlite"); flag == nil || *flag {
		t.Fatalf("forged checkout exists=%v", flag)
	}

	log := postCommit(t, db, sha, dir, "use-sqlite")
	if strings.Contains(log, "rejected") {
		t.Fatalf("upgrade was logged as a rejection: %s", log)
	}
	if flag := edgeExists(t, db, sha, "use-sqlite"); flag == nil || !*flag {
		t.Fatalf("verified retry exists=%v", flag)
	}

	log = postCommit(t, db, sha, gone, "use-sqlite")
	if flag := edgeExists(t, db, sha, "use-sqlite"); flag == nil || !*flag {
		t.Fatalf("later miss downgraded exists=%v log=%s", flag, log)
	}
}

func TestAutoLinkDoesNotPromoteAManualLink(t *testing.T) {
	dir, g := testRepo(t)
	sha := strings.TrimSpace(g("rev-parse", "HEAD"))
	db := openDecisionDB(t)
	if _, err := Add(db, RecordInput{
		ID: "use-sqlite", Statement: "Keep the collector store in SQLite.", Status: StatusDecision,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Insert([]record.Record{{
		Signal: "logs", Name: record.Str("sdf.git.commit"),
		Attributes: map[string]any{"vcs.ref.head.revision": sha},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Link(db, EdgeInput{
		Relation: RelImplements,
		From:     Endpoint{Kind: KindCommit, Ref: sha},
		To:       Endpoint{Kind: KindDecision, Ref: "use-sqlite"},
	}); err != nil {
		t.Fatal(err)
	}
	postCommit(t, db, sha, dir, "use-sqlite")
	if flag := edgeExists(t, db, sha, "use-sqlite"); flag != nil || edgeUnchecked(t, db, sha, "use-sqlite") {
		t.Fatalf("manual link exists=%v unchecked=%v", boolText(flag), edgeUnchecked(t, db, sha, "use-sqlite"))
	}
}

func TestAutoLinkCapsAndCachesExistsChecks(t *testing.T) {
	prev := maxCommitExistsChecks
	maxCommitExistsChecks = 1
	t.Cleanup(func() { maxCommitExistsChecks = prev })

	dir, g := testRepo(t)
	first := strings.TrimSpace(g("rev-parse", "HEAD"))
	g("commit", "-q", "--allow-empty", "-m", "second")
	second := strings.TrimSpace(g("rev-parse", "HEAD"))
	if first == second {
		t.Fatal("second commit matched the first")
	}
	db := openDecisionDB(t)
	for _, id := range []string{"one", "two"} {
		if _, err := Add(db, RecordInput{
			ID: id, Statement: "Keep " + id + ".", Status: StatusDecision,
		}); err != nil {
			t.Fatal(err)
		}
	}
	postCommits(t, db, []commitEvent{
		{first, dir, "one"},
		{second, dir, "one"},
		{first, dir, "two"},
	})
	if flag := edgeExists(t, db, first, "one"); flag == nil || !*flag {
		t.Fatalf("first check exists=%v", boolText(flag))
	}
	if flag := edgeExists(t, db, second, "one"); flag == nil || *flag || !edgeUnchecked(t, db, second, "one") {
		t.Fatalf("check past the cap exists=%v unchecked=%v", boolText(flag), edgeUnchecked(t, db, second, "one"))
	}
	if flag := edgeExists(t, db, first, "two"); flag == nil || !*flag {
		t.Fatalf("cached check exists=%v", boolText(flag))
	}
}

type commitEvent struct {
	sha, repo, id string
}

func postCommits(t *testing.T, db *store.Store, events []commitEvent) string {
	t.Helper()
	recs := make([]record.Record, 0, len(events))
	for _, ev := range events {
		attrs := map[string]any{
			"vcs.ref.head.revision": ev.sha,
			AttrGitDecision:         ev.id,
		}
		if ev.repo != "" {
			attrs["sdf.git.repo"] = ev.repo
		}
		recs = append(recs, record.Record{
			Signal:     "logs",
			Name:       record.Str("sdf.git.commit"),
			Attributes: attrs,
			Resource:   map[string]any{},
		})
	}
	if _, err := db.Insert(WithoutGitDecisionAttributes(recs)); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	if err := AutoLinkGitCommits(db, recs, &log); err != nil {
		t.Fatal(err)
	}
	return log.String()
}

func boolText(v *bool) string {
	if v == nil {
		return "nil"
	}
	if *v {
		return "true"
	}
	return "false"
}

func openDecisionDB(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func postCommit(t *testing.T, db *store.Store, sha, repo, id string) string {
	t.Helper()
	attrs := map[string]any{
		"vcs.ref.head.revision": sha,
		AttrGitDecision:         id,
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
	stored := WithoutGitDecisionAttributes([]record.Record{rec})
	if _, err := db.Insert(stored); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	if err := AutoLinkGitCommits(db, []record.Record{rec}, &log); err != nil {
		t.Fatal(err)
	}
	return log.String()
}

func edgeExists(t *testing.T, db *store.Store, sha, id string) *bool {
	t.Helper()
	return findEdge(t, db, sha, id).Exists
}

func edgeUnchecked(t *testing.T, db *store.Store, sha, id string) bool {
	t.Helper()
	return findEdge(t, db, sha, id).ExistsUnchecked
}

func findEdge(t *testing.T, db *store.Store, sha, id string) Edge {
	t.Helper()
	g, err := Load(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range g.Edges {
		if e.Relation == RelImplements && e.From.Kind == KindCommit && e.From.Ref == sha && e.To.Ref == id {
			return e
		}
	}
	t.Fatalf("no implements edge for %s -> %s", sha, id)
	return Edge{}
}

func TestAutoLinkSkipsGitForUnknownAndRetracted(t *testing.T) {
	prevCap := maxCommitExistsChecks
	maxCommitExistsChecks = 1
	prev := runCommitExists
	calls := 0
	runCommitExists = func(context.Context, string, string) error {
		calls++
		return nil
	}
	t.Cleanup(func() {
		maxCommitExistsChecks = prevCap
		runCommitExists = prev
	})

	db := openDecisionDB(t)
	for _, id := range []string{"keep", "gone"} {
		if _, err := Add(db, RecordInput{ID: id, Statement: "Keep " + id + ".", Status: StatusDecision}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Retract(db, RetractInput{ID: "gone", Reason: "withdrawn"}); err != nil {
		t.Fatal(err)
	}
	const (
		unknownSHA = "1111111111111111111111111111111111111111"
		retractSHA = "2222222222222222222222222222222222222222"
		keepSHA    = "3333333333333333333333333333333333333333"
		stall      = "/tmp/stall-408"
	)
	postCommits(t, db, []commitEvent{
		{unknownSHA, stall, "no-such"},
		{retractSHA, stall, "gone"},
		{keepSHA, stall, "keep"},
	})
	if calls != 1 {
		t.Fatalf("git calls %d, want 1 for the live decision only", calls)
	}
	if flag := edgeExists(t, db, keepSHA, "keep"); flag == nil || !*flag {
		t.Fatalf("live decision exists=%s", boolText(flag))
	}
	if hasImplements(t, db, unknownSHA) || hasImplements(t, db, retractSHA) {
		t.Fatal("unknown or retracted id stored an edge")
	}
}

func TestAutoLinkGitBudgetBoundsTheBatch(t *testing.T) {
	prev := runCommitExists
	calls := 0
	runCommitExists = func(ctx context.Context, _, _ string) error {
		calls++
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
			return nil
		}
	}
	t.Cleanup(func() { runCommitExists = prev })

	db := openDecisionDB(t)
	var events []commitEvent
	for i := 0; i < 4; i++ {
		id := "d" + string(rune('0'+i))
		if _, err := Add(db, RecordInput{ID: id, Statement: "Keep " + id + ".", Status: StatusDecision}); err != nil {
			t.Fatal(err)
		}
		events = append(events, commitEvent{
			sha:  strings.Repeat(string(rune('1'+i)), 40),
			repo: "/tmp/stall-408",
			id:   id,
		})
	}
	start := time.Now()
	postCommits(t, db, events)
	elapsed := time.Since(start)
	if elapsed < 4*time.Second || elapsed > 7*time.Second {
		t.Fatalf("batch git time %s, calls %d", elapsed, calls)
	}
	if calls < 1 || calls > 2 {
		t.Fatalf("git calls %d", calls)
	}
	if flag := edgeExists(t, db, events[0].sha, events[0].id); flag == nil || !*flag {
		t.Fatalf("first check exists=%s", boolText(flag))
	}
	for _, ev := range events[1:] {
		if flag := edgeExists(t, db, ev.sha, ev.id); flag == nil || *flag || !edgeUnchecked(t, db, ev.sha, ev.id) {
			t.Fatalf("%s exists=%s unchecked=%v", ev.id, boolText(flag), edgeUnchecked(t, db, ev.sha, ev.id))
		}
	}
}

func TestGitInvocationLimitsReserveWaitDelay(t *testing.T) {
	timeout, wait, ok := gitInvocationLimits(context.Background())
	if !ok || timeout != commitExistsTimeout || wait != commitExistsWaitDelay {
		t.Fatalf("unbounded timeout=%s wait=%s ok=%v", timeout, wait, ok)
	}
	wide, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	timeout, wait, ok = gitInvocationLimits(wide)
	if !ok || timeout != commitExistsTimeout || wait != commitExistsWaitDelay {
		t.Fatalf("wide deadline timeout=%s wait=%s ok=%v", timeout, wait, ok)
	}
	tight, cancelTight := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancelTight()
	timeout, wait, ok = gitInvocationLimits(tight)
	if !ok || wait != commitExistsWaitDelay || timeout <= 0 || timeout+wait > 820*time.Millisecond {
		t.Fatalf("tight timeout=%s wait=%s ok=%v", timeout, wait, ok)
	}
	short, cancelShort := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelShort()
	if _, _, ok = gitInvocationLimits(short); ok {
		t.Fatal("deadline shorter than WaitDelay still starts git")
	}
}

func TestAutoLinkGitBudgetStartsAtFirstLookup(t *testing.T) {
	prevHook := beforePrepareImplements
	prevStart := onExistsBudgetStart
	prevRun := runCommitExists
	t.Cleanup(func() {
		beforePrepareImplements = prevHook
		onExistsBudgetStart = prevStart
		runCommitExists = prevRun
	})

	started := 0
	onExistsBudgetStart = func() { started++ }
	runCommitExists = func(context.Context, string, string) error {
		t.Fatal("git ran for an unknown decision")
		return nil
	}
	db := openDecisionDB(t)
	postCommit(t, db, strings.Repeat("a", 40), "/tmp/stall-408", "missing-decision")
	if started != 0 {
		t.Fatalf("budget started %d times before a real lookup", started)
	}

	if _, err := Add(db, RecordInput{ID: "keep", Statement: "Keep it.", Status: StatusDecision}); err != nil {
		t.Fatal(err)
	}
	beforePrepareImplements = func() { time.Sleep(800 * time.Millisecond) }
	var remain time.Duration
	calls := 0
	runCommitExists = func(ctx context.Context, _, _ string) error {
		calls++
		dl, ok := ctx.Deadline()
		if !ok {
			t.Fatal("git context has no deadline")
		}
		remain = time.Until(dl)
		return nil
	}
	postCommit(t, db, strings.Repeat("b", 40), "/tmp/stall-408", "keep")
	if calls != 1 || started != 1 {
		t.Fatalf("calls %d budget starts %d", calls, started)
	}
	if remain < 4500*time.Millisecond {
		t.Fatalf("git budget remaining %s; the clock started before the lookup", remain)
	}
}

func TestAutoLinkUncheckedIsDistinctAndUpgradeable(t *testing.T) {
	prevCap := maxCommitExistsChecks
	prevRun := runCommitExists
	t.Cleanup(func() {
		maxCommitExistsChecks = prevCap
		runCommitExists = prevRun
	})

	db := openDecisionDB(t)
	for _, id := range []string{"one", "two", "three"} {
		if _, err := Add(db, RecordInput{ID: id, Statement: "Keep " + id + ".", Status: StatusDecision}); err != nil {
			t.Fatal(err)
		}
	}
	const (
		capped = "1111111111111111111111111111111111111111"
		first  = "2222222222222222222222222222222222222222"
		miss   = "3333333333333333333333333333333333333333"
	)
	maxCommitExistsChecks = 1
	calls := 0
	runCommitExists = func(context.Context, string, string) error {
		calls++
		return nil
	}
	postCommits(t, db, []commitEvent{
		{first, "/tmp/stall-408", "one"},
		{capped, "/tmp/stall-408", "two"},
	})
	if calls != 1 {
		t.Fatalf("git calls %d", calls)
	}
	if flag := edgeExists(t, db, first, "one"); flag == nil || !*flag || edgeUnchecked(t, db, first, "one") {
		t.Fatalf("checked edge exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, first, "one"))
	}
	if flag := edgeExists(t, db, capped, "two"); flag == nil || *flag || !edgeUnchecked(t, db, capped, "two") {
		t.Fatalf("cap-cut exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, capped, "two"))
	}

	maxCommitExistsChecks = 32
	postCommit(t, db, capped, "/tmp/stall-408", "two")
	if flag := edgeExists(t, db, capped, "two"); flag == nil || !*flag || edgeUnchecked(t, db, capped, "two") {
		t.Fatalf("upgraded cap-cut exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, capped, "two"))
	}

	runCommitExists = func(context.Context, string, string) error {
		return errors.New("not a commit")
	}
	postCommit(t, db, miss, "/tmp/stall-408", "three")
	if flag := edgeExists(t, db, miss, "three"); flag == nil || *flag || edgeUnchecked(t, db, miss, "three") {
		t.Fatalf("git miss exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, miss, "three"))
	}
	maxCommitExistsChecks = 0
	runCommitExists = func(context.Context, string, string) error {
		t.Fatal("cap-cut retry asked git")
		return nil
	}
	postCommit(t, db, miss, "/tmp/stall-408", "three")
	if flag := edgeExists(t, db, miss, "three"); flag == nil || *flag || edgeUnchecked(t, db, miss, "three") {
		t.Fatalf("git miss rewritten exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, miss, "three"))
	}

	if _, err := Add(db, RecordInput{ID: "four", Statement: "Keep four.", Status: StatusDecision}); err != nil {
		t.Fatal(err)
	}
	const held = "4444444444444444444444444444444444444444"
	maxCommitExistsChecks = 0
	runCommitExists = func(context.Context, string, string) error {
		t.Fatal("not-checked insert asked git")
		return nil
	}
	postCommit(t, db, held, "/tmp/stall-408", "four")
	if flag := edgeExists(t, db, held, "four"); flag == nil || *flag || !edgeUnchecked(t, db, held, "four") {
		t.Fatalf("budget-style cap exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, held, "four"))
	}
	maxCommitExistsChecks = 32
	runCommitExists = func(context.Context, string, string) error {
		return errors.New("not a commit")
	}
	postCommit(t, db, held, "/tmp/stall-408", "four")
	if flag := edgeExists(t, db, held, "four"); flag == nil || *flag || edgeUnchecked(t, db, held, "four") {
		t.Fatalf("not-checked settled to a git miss exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, held, "four"))
	}
	runCommitExists = func(context.Context, string, string) error {
		t.Fatal("stored true asked git")
		return nil
	}
	postCommit(t, db, first, "/tmp/real", "one")
	if flag := edgeExists(t, db, first, "one"); flag == nil || !*flag || edgeUnchecked(t, db, first, "one") {
		t.Fatalf("stored true exists=%s unchecked=%v", boolText(flag), edgeUnchecked(t, db, first, "one"))
	}
}

func hasImplements(t *testing.T, db *store.Store, sha string) bool {
	t.Helper()
	g, err := Load(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range g.Edges {
		if e.Relation == RelImplements && e.From.Kind == KindCommit && e.From.Ref == sha {
			return true
		}
	}
	return false
}

func testRepo(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = sdf\n\temail = sdf@example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = testGitEnv(cfg)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	g("init", "-q", "-b", "main")
	g("commit", "-q", "--allow-empty", "-m", dir)
	return dir, g
}

func hashObject(t *testing.T, dir, body string) string {
	t.Helper()
	cmd := exec.Command("git", "hash-object", "-w", "--stdin")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(body)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func testGitEnv(cfg string) []string {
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
