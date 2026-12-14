//go:build e2e

package e2e

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGitCommitUnderHomeStaysLinked commits through the real hooks in a
// repository under the test HOME. sdf hook emit must post sdf.git.repo as
// sent, so the trailer links the commit and the receiver finds it in that
// checkout (exists: true).
func TestGitCommitUnderHomeStaysLinked(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := startServe(t)
	parsed, err := url.Parse(srv.httpBase)
	if err != nil {
		t.Fatal(err)
	}
	gitEnv := cleanEnv("HOME="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	sh := func(workdir, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = gitEnv
		cmd.Dir = workdir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	repo := filepath.Join(home, "src", "feature-task-queue")
	if err := os.MkdirAll(filepath.Dir(repo), 0o755); err != nil {
		t.Fatal(err)
	}
	sh(dir, "git", "init", "-q", "-b", "feature/task-queue-bugfix", repo)
	sh(repo, "git", "config", "user.email", "e2e@example.com")
	sh(repo, "git", "config", "user.name", "e2e")
	sh(repo, binPath(t), "init", "--git-hooks", "--port", parsed.Port())
	sh(dir, binPath(t), "decision", "add", "--db", srv.db, "--id", "home-linked", "--status", "decision",
		"--decided-by=e2e", "--statement", "Commits under HOME stay linked.")
	sh(repo, "git", "commit", "-q", "--allow-empty", "-m", "Link a commit under HOME",
		"--trailer", "SDF-Decision: home-linked")
	sha := sh(repo, "git", "rev-parse", "HEAD")
	srv.stop(t)

	out, err := exec.Command(binPath(t), "decision", "list", "--db", srv.db, "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var graph struct {
		Edges []struct {
			Relation string `json:"relation"`
			From     struct {
				Kind string `json:"kind"`
				Ref  string `json:"ref"`
			} `json:"from"`
			To struct {
				Kind string `json:"kind"`
				Ref  string `json:"ref"`
			} `json:"to"`
			Exists *bool `json:"exists"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(out, &graph); err != nil {
		t.Fatalf("list not JSON: %v\n%s", err, out)
	}
	for _, e := range graph.Edges {
		if e.Relation == "implements" && e.From.Kind == "commit" && e.From.Ref == sha && e.To.Ref == "home-linked" {
			// exists is true only when CommitExists found the sha in the
			// sdf.git.repo checkout, so a rewritten path reads false.
			if e.Exists == nil || !*e.Exists {
				t.Fatalf("commit %s under HOME is linked but not found in its checkout: %s", sha, out)
			}
			return
		}
	}
	t.Fatalf("commit %s under HOME was not linked: %s", sha, out)
}
