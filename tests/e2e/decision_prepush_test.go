//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPrePushHookWarnsBlocksAndFailsOpen installs the hooks with the real
// `sdf init --git-hooks --db`, commits inside a Grok CLI session into a
// running sdf serve, and pushes to a local bare remote. The pre-push hook
// warns about a commit with no decision (the push succeeds). Block mode
// rejects a trailer and a link that was not confirmed in the checkout.
// Strict block fails closed when the store is gone. Warn still continues.
func TestPrePushHookWarnsBlocksAndFailsOpen(t *testing.T) {
	const session = "grok-prepush-e2e-7d21"
	dir := t.TempDir()
	srv := startServe(t)
	parsed, err := url.Parse(srv.httpBase)
	if err != nil {
		t.Fatal(err)
	}
	env := cleanEnv("HOME="+filepath.Join(dir, "home"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	run := func(extra []string, workdir, name string, args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = append(append([]string{}, env...), extra...)
		cmd.Dir = workdir
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return 0, string(out)
	}
	must := func(extra []string, workdir, name string, args ...string) string {
		t.Helper()
		code, out := run(extra, workdir, name, args...)
		if code != 0 {
			t.Fatalf("%s %v: exit %d\n%s", name, args, code, out)
		}
		return strings.TrimSpace(out)
	}
	agent := []string{"GROK_SESSION_ID=" + session}
	repo, remote := filepath.Join(dir, "repo"), filepath.Join(dir, "remote.git")
	must(nil, dir, "git", "init", "-q", "--bare", remote)
	must(nil, dir, "git", "init", "-q", "-b", "main", repo)
	must(nil, repo, "git", "config", "user.email", "e2e@example.com")
	must(nil, repo, "git", "config", "user.name", "e2e")
	must(nil, repo, "git", "remote", "add", "origin", remote)
	installed := must(nil, repo, binPath(t), "init", "--git-hooks", "--port", parsed.Port(), "--db", srv.db)
	if !strings.Contains(installed, "pre-push reads the store "+srv.db) {
		t.Fatal(installed)
	}
	commit := func(extra []string, msg string, args ...string) string {
		t.Helper()
		must(extra, repo, "git", append([]string{"commit", "-q", "--allow-empty", "-m", msg}, args...)...)
		return must(nil, repo, "git", "rev-parse", "HEAD")
	}
	c1 := commit(agent, "Store hot attributes in columns")
	c2 := commit(agent, "Add the columns migration", "--trailer", "SDF-Decision: store-columns")
	c3 := commit(agent, "Backfill the columns")
	srv.stop(t)

	code, out := run(nil, repo, "git", "push", "origin", c1+":refs/heads/main")
	if code != 0 || !strings.Contains(out, "1 of 1 pushed commits recorded in SDF implement no decision") || !strings.Contains(out, "commit:"+c1) ||
		!strings.Contains(out, "session: "+session) || !strings.Contains(out, "The push continues (warn mode)") {
		t.Fatalf("warn: exit %d\n%s", code, out)
	}

	must(nil, dir, binPath(t), "decision", "add", "--db", srv.db, "--id", "store-columns", "--status", "decision",
		"--decided-by=e2e", "--statement", "Store hot attributes in their own columns.")
	must(nil, repo, "git", "config", "sdf.prePush", "block")
	code, out = run(nil, repo, "git", "push", "origin", c2+":refs/heads/main")
	if code == 0 || !strings.Contains(out, "commit:"+c2) || !strings.Contains(out, "not covered in block mode") || !strings.Contains(out, "which is a claim") {
		t.Fatalf("trailer: exit %d\n%s", code, out)
	}
	code, out = run(nil, repo, "git", "push", "origin", c3+":refs/heads/main")
	if code == 0 || !strings.Contains(out, "Push blocked") || !strings.Contains(out, "commit:"+c3) {
		t.Fatalf("block: exit %d\n%s", code, out)
	}
	// The link runs outside the checkout, so git does not confirm c3 and
	// the stored exists flag stays unset. Strict block still rejects it.
	must(nil, dir, binPath(t), "decision", "link", "--db", srv.db, "--relation", "implements",
		"--from", "commit:"+c3, "--to", "decision:store-columns")
	code, out = run(nil, repo, "git", "push", "origin", "main")
	if code == 0 || !strings.Contains(out, "commit:"+c3) || !strings.Contains(out, "not covered") {
		t.Fatalf("unconfirmed link: exit %d\n%s", code, out)
	}

	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(srv.db + suffix)
	}
	c4 := commit(agent, "Tidy up")
	code, out = run(nil, repo, "git", "push", "origin", "main")
	if code == 0 || !strings.Contains(out, "no SDF store at") || !strings.Contains(out, "Push blocked") || strings.Contains(out, "The push continues") {
		t.Fatalf("store gone block: exit %d\n%s", code, out)
	}
	if head := must(nil, remote, "git", "rev-parse", "main"); head != c1 {
		t.Fatalf("remote main %s, want %s", head, c1)
	}
	must(nil, repo, "git", "config", "sdf.prePush", "warn")
	code, out = run(nil, repo, "git", "push", "origin", "main")
	if code != 0 || !strings.Contains(out, "pre-push decision check skipped: no SDF store at") || !strings.Contains(out, "The push continues") {
		t.Fatalf("store gone warn: exit %d\n%s", code, out)
	}
	if head := must(nil, remote, "git", "rev-parse", "main"); head != c4 {
		t.Fatalf("remote main %s, want %s", head, c4)
	}
}

// TestPrePushBlockRejectsForgedTrailerAndUnseenCommit is the #409 pair:
// a commit that only carries an SDF-Decision trailer, and a commit the
// hook never saw and that has no exists=true edge. Block exits 1 and
// names the SHA. Warn exits 0. --trust-trailers keeps the old block rules.
func TestPrePushBlockRejectsForgedTrailerAndUnseenCommit(t *testing.T) {
	dir := t.TempDir()
	srv := startServe(t)
	parsed, err := url.Parse(srv.httpBase)
	if err != nil {
		t.Fatal(err)
	}
	env := cleanEnv("HOME="+filepath.Join(dir, "home"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	run := func(extra []string, workdir, name string, args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = append(append([]string{}, env...), extra...)
		cmd.Dir = workdir
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return 0, string(out)
	}
	must := func(extra []string, workdir, name string, args ...string) string {
		t.Helper()
		code, out := run(extra, workdir, name, args...)
		if code != 0 {
			t.Fatalf("%s %v: exit %d\n%s", name, args, code, out)
		}
		return strings.TrimSpace(out)
	}
	repo, remote := filepath.Join(dir, "repo"), filepath.Join(dir, "remote.git")
	must(nil, dir, "git", "init", "-q", "--bare", remote)
	must(nil, dir, "git", "init", "-q", "-b", "main", repo)
	must(nil, repo, "git", "config", "user.email", "e2e@example.com")
	must(nil, repo, "git", "config", "user.name", "e2e")
	must(nil, repo, "git", "remote", "add", "origin", remote)
	must(nil, repo, binPath(t), "init", "--git-hooks", "--port", parsed.Port(), "--db", srv.db)
	must(nil, dir, binPath(t), "decision", "add", "--db", srv.db, "--id", "store-columns", "--status", "decision",
		"--decided-by=e2e", "--statement", "Store hot attributes in their own columns.")
	must(nil, repo, "git", "commit", "-q", "--allow-empty", "-m", "root")
	root := must(nil, repo, "git", "rev-parse", "HEAD")
	must(nil, repo, "git", "push", "-q", "--no-verify", "origin", "main")

	// core.hooksPath=/dev/null skips post-commit. git commit --no-verify
	// does not: that flag skips pre-commit and commit-msg only, and the
	// hook would then auto-link the trailer with exists=true.
	must(nil, repo, "git", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "forged claim", "--trailer", "SDF-Decision: store-columns")
	forged := must(nil, repo, "git", "rev-parse", "HEAD")
	must(nil, repo, "git", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "never seen")
	unseen := must(nil, repo, "git", "rev-parse", "HEAD")
	srv.stop(t)

	prePush := func(mode string, extra ...string) (int, string) {
		t.Helper()
		args := []string{"decision", "pre-push", "--db", srv.db, "--remote", "origin", "--mode", mode}
		args = append(args, extra...)
		cmd := exec.Command(binPath(t), args...)
		cmd.Dir = repo
		cmd.Env = env
		cmd.Stdin = strings.NewReader("refs/heads/main " + unseen + " refs/heads/main " + root + "\n")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, string(out)
	}
	code, out := prePush("block")
	if code != 1 || !strings.Contains(out, "commit:"+forged) || !strings.Contains(out, "commit:"+unseen) || !strings.Contains(out, "which is a claim") {
		t.Fatalf("block: exit %d\n%s", code, out)
	}
	code, out = prePush("warn")
	if code != 0 || strings.Contains(out, unseen) || !strings.Contains(out, "trailer claim") {
		t.Fatalf("warn: exit %d\n%s", code, out)
	}
	code, out = prePush("block", "--trust-trailers")
	if code != 0 || strings.Contains(out, unseen) || !strings.Contains(out, "trailer claim") {
		t.Fatalf("trust-trailers: exit %d\n%s", code, out)
	}
}

// TestPrePushBlockRejectsInstalledHookTrailer is the forged SDF-Decision
// trailer with the real post-commit hook installed. The hook posts the
// claim, auto-link stores exists=true, and strict block still exits 1 and
// names the SHA. sdf decision link from that checkout then unblocks it.
func TestPrePushBlockRejectsInstalledHookTrailer(t *testing.T) {
	dir := t.TempDir()
	srv := startServe(t)
	parsed, err := url.Parse(srv.httpBase)
	if err != nil {
		t.Fatal(err)
	}
	env := cleanEnv("HOME="+filepath.Join(dir, "home"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	run := func(workdir, name string, args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = env
		cmd.Dir = workdir
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return 0, string(out)
	}
	must := func(workdir, name string, args ...string) string {
		t.Helper()
		code, out := run(workdir, name, args...)
		if code != 0 {
			t.Fatalf("%s %v: exit %d\n%s", name, args, code, out)
		}
		return strings.TrimSpace(out)
	}
	repo := filepath.Join(dir, "repo")
	must(dir, "git", "init", "-q", "-b", "main", repo)
	must(repo, "git", "config", "user.email", "e2e@example.com")
	must(repo, "git", "config", "user.name", "e2e")
	must(repo, binPath(t), "init", "--git-hooks", "--port", parsed.Port(), "--db", srv.db)
	must(dir, binPath(t), "decision", "add", "--db", srv.db, "--id", "real-dec", "--status", "decision",
		"--decided-by=e2e", "--statement", "A decision the trailer only claims.")
	must(repo, "git", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "root")
	root := must(repo, "git", "rev-parse", "HEAD")
	must(repo, "git", "commit", "-q", "--allow-empty", "-m", "forged claim", "--trailer", "SDF-Decision: real-dec")
	sha := must(repo, "git", "rev-parse", "HEAD")
	if !edgeExistsTrue(t, srv.db, sha) {
		t.Fatal("hook did not store an exists=true implements edge")
	}

	prePush := func(args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(binPath(t), append([]string{"decision", "pre-push", "--db", srv.db, "--remote", "origin"}, args...)...)
		cmd.Dir = repo
		cmd.Env = env
		cmd.Stdin = strings.NewReader("refs/heads/main " + sha + " refs/heads/main " + root + "\n")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, string(out)
	}
	code, out := prePush("--mode", "block")
	if code != 1 || !strings.Contains(out, "commit:"+sha) || !strings.Contains(out, "Push blocked") || !strings.Contains(out, "link it:") {
		t.Fatalf("hook trailer: exit %d\n%s", code, out)
	}
	must(repo, binPath(t), "decision", "link", "--db", srv.db, "--relation", "implements",
		"--from", "commit:"+sha, "--to", "decision:real-dec")
	code, out = prePush("--mode", "block")
	if code != 0 || strings.Contains(out, "not covered") || strings.Contains(out, "commit:"+sha) {
		t.Fatalf("after decision link: exit %d\n%s", code, out)
	}
}

// TestPrePushBlockRejectsForgedCommitAtRealCheckout posts sdf.git.commit
// with no session to the unauthenticated receiver and names the real
// checkout, so auto-link stores exists=true. Strict block still exits 1
// and names the SHA.
func TestPrePushBlockRejectsForgedCommitAtRealCheckout(t *testing.T) {
	dir := t.TempDir()
	srv := startServe(t)
	env := cleanEnv("HOME="+filepath.Join(dir, "home"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	must := func(workdir, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = env
		cmd.Dir = workdir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	repo := filepath.Join(dir, "repo")
	must(dir, "git", "init", "-q", "-b", "main", repo)
	must(repo, "git", "config", "user.email", "e2e@example.com")
	must(repo, "git", "config", "user.name", "e2e")
	must(dir, binPath(t), "decision", "add", "--db", srv.db, "--id", "real-dec", "--status", "decision",
		"--decided-by=e2e", "--statement", "A decision a forged event claims.")
	must(repo, "git", "commit", "-q", "--allow-empty", "-m", "root")
	root := must(repo, "git", "rev-parse", "HEAD")
	must(repo, "git", "commit", "-q", "--allow-empty", "-m", "unseen work")
	sha := must(repo, "git", "rev-parse", "HEAD")
	payload := []byte(fmt.Sprintf(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"sdf"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"%d","body":{"stringValue":"sdf.git.commit"},"attributes":[{"key":"event.name","value":{"stringValue":"sdf.git.commit"}},{"key":"sdf.git.decision","value":{"stringValue":"real-dec"}},{"key":"vcs.ref.head.revision","value":{"stringValue":%q}},{"key":"sdf.git.repo","value":{"stringValue":%q}},{"key":"sdf.git.branch","value":{"stringValue":"main"}}]}]}]}]}`, time.Now().UnixNano(), sha, repo))
	postJSON(t, srv.httpBase+"/v1/logs", payload)
	if !edgeExistsTrue(t, srv.db, sha) {
		t.Fatal("forged event did not store an exists=true implements edge")
	}
	cmd := exec.Command(binPath(t), "decision", "pre-push", "--db", srv.db, "--remote", "origin", "--mode", "block")
	cmd.Dir = repo
	cmd.Env = env
	cmd.Stdin = strings.NewReader("refs/heads/main " + sha + " refs/heads/main " + root + "\n")
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if code != 1 || !strings.Contains(string(out), "commit:"+sha) || !strings.Contains(string(out), "Push blocked") {
		t.Fatalf("forged checkout event: exit %d\n%s", code, out)
	}
}

func edgeExistsTrue(t *testing.T, db, sha string) bool {
	t.Helper()
	cmd := exec.Command(binPath(t), "decision", "list", "--db", db, "--json")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("decision list: %v\n%s", err, out)
	}
	var doc struct {
		Edges []struct {
			Relation string `json:"relation"`
			From     struct {
				Ref string `json:"ref"`
			} `json:"from"`
			Exists *bool `json:"exists"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("decision list: %v\n%s", err, out)
	}
	for _, e := range doc.Edges {
		if e.Relation == "implements" && e.From.Ref == sha && e.Exists != nil && *e.Exists {
			return true
		}
	}
	t.Logf("decision list\n%s", out)
	return false
}
