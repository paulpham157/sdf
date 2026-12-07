package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
)

const deadbeefSHA = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

func TestDecisionLinkCommitExists(t *testing.T) {
	repoA, shaA := emptyCommitRepo(t, "a")
	repoB, shaB := emptyCommitRepo(t, "b")
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "Link a commit that exists in the checkout.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}

	t.Run("repo flag", func(t *testing.T) {
		out := run(t, "decision", "link", "--db", dbPath, "--repo", repoA,
			"--relation", "implements", "--from", "commit:"+strings.ToUpper(shaA), "--to", "decision:exists-check")
		if out.code != 0 || out.stdout != "" || out.stderr != "" {
			t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
		}
		if !commitImplements(t, dbPath, shaA) {
			t.Fatal("edge was not stored")
		}
	})

	t.Run("current directory", func(t *testing.T) {
		t.Chdir(repoB)
		out := run(t, "decision", "link", "--db", dbPath,
			"--relation", "implements", "--from", "commit:"+shaB, "--to", "decision:exists-check")
		if out.code != 0 || out.stdout != "" || out.stderr != "" {
			t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
		}
		if !commitImplements(t, dbPath, shaB) {
			t.Fatal("edge was not stored")
		}
	})

	t.Run("short sha", func(t *testing.T) {
		out := run(t, "decision", "link", "--db", dbPath, "--repo", repoA,
			"--relation", "implements", "--from", "commit:"+shaA[:12], "--to", "decision:exists-check")
		if out.code == 0 || !strings.Contains(out.stderr, "commit ref must be 40 hex characters") {
			t.Fatalf("%d %q", out.code, out.stderr)
		}
	})

	t.Run("other repo", func(t *testing.T) {
		// shaB exists in repoB. repoA does not have that object.
		out := run(t, "decision", "link", "--db", dbPath, "--repo", repoA,
			"--relation", "validates", "--from", "commit:"+shaB, "--to", "decision:exists-check")
		if out.code == 0 || !strings.Contains(out.stderr, "does not exist in checkout") || !strings.Contains(out.stderr, repoA) {
			t.Fatalf("%d %q", out.code, out.stderr)
		}
		if commitRelation(t, dbPath, shaB, decision.RelValidates) {
			t.Fatal("stored an edge for a SHA that exists only in another repo")
		}
	})

	t.Run("deleted checkout", func(t *testing.T) {
		gone := filepath.Join(t.TempDir(), "gone")
		out := run(t, "decision", "link", "--db", dbPath, "--repo", gone,
			"--relation", "implements", "--from", "commit:"+shaA, "--to", "decision:exists-check")
		if out.code == 0 || !strings.Contains(out.stderr, "checkout does not exist") || !strings.Contains(out.stderr, gone) {
			t.Fatalf("%d %q", out.code, out.stderr)
		}
	})

	t.Run("not a git repository", func(t *testing.T) {
		empty := t.TempDir()
		out := run(t, "decision", "link", "--db", dbPath, "--repo", empty,
			"--relation", "implements", "--from", "commit:"+shaA, "--to", "decision:exists-check")
		if out.code == 0 || !strings.Contains(out.stderr, "not a git repository") || !strings.Contains(out.stderr, empty) {
			t.Fatalf("%d %q", out.code, out.stderr)
		}
	})

	t.Run("not a directory", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := run(t, "decision", "link", "--db", dbPath, "--repo", file,
			"--relation", "implements", "--from", "commit:"+shaA, "--to", "decision:exists-check")
		if out.code == 0 || !strings.Contains(out.stderr, "not a directory") {
			t.Fatalf("%d %q", out.code, out.stderr)
		}
	})

	t.Run("telemetry is not enough for an explicit repo", func(t *testing.T) {
		db := openStore(t, dbPath)
		if _, err := db.Insert([]record.Record{{
			Signal:     "logs",
			Name:       record.Str("sdf.git.commit"),
			Attributes: map[string]any{"vcs.ref.head.revision": deadbeefSHA},
			Resource:   map[string]any{},
		}}); err != nil {
			t.Fatal(err)
		}
		out := run(t, "decision", "link", "--db", dbPath, "--repo", repoA,
			"--relation", "implements", "--from", "commit:"+deadbeefSHA, "--to", "decision:exists-check")
		if out.code == 0 || !strings.Contains(out.stderr, "does not exist in checkout") {
			t.Fatalf("%d %q", out.code, out.stderr)
		}
		if commitImplements(t, dbPath, deadbeefSHA) {
			t.Fatal("stored an edge for a SHA telemetry named that git does not have")
		}
	})

	t.Run("git dir from another repository", func(t *testing.T) {
		t.Setenv("GIT_DIR", filepath.Join(repoB, ".git"))
		out := run(t, "decision", "link", "--db", dbPath, "--repo", repoA,
			"--relation", "contradicts", "--from", "commit:"+shaB, "--to", "decision:exists-check")
		if out.code == 0 || !strings.Contains(out.stderr, "does not exist in checkout") {
			t.Fatalf("%d %q", out.code, out.stderr)
		}
		if commitRelation(t, dbPath, shaB, decision.RelContradicts) {
			t.Fatal("GIT_DIR made a SHA from another repository look present")
		}
	})
}

func TestDecisionLinkRepoUsage(t *testing.T) {
	if out := run(t, "decision", "link", "--help"); out.code != 0 || !strings.Contains(out.stdout, "[--repo PATH]") {
		t.Fatalf("%d %q", out.code, out.stdout)
	}
	if out := run(t, "decision", "link", "--repo"); out.code != 2 || !strings.Contains(out.stderr, "--repo requires a path") {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
	if out := run(t, "decision", "link", "--repo="); out.code != 2 || !strings.Contains(out.stderr, "--repo requires a path") {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
}

func emptyCommitRepo(t *testing.T, mark string) (dir, sha string) {
	t.Helper()
	dir = t.TempDir()
	env := append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=sdf",
		"GIT_AUTHOR_EMAIL=sdf@example.invalid",
		"GIT_COMMITTER_NAME=sdf",
		"GIT_COMMITTER_EMAIL=sdf@example.invalid",
	)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "sdf@example.invalid")
	git("config", "user.name", "sdf")
	if err := os.WriteFile(filepath.Join(dir, "mark.txt"), []byte(mark+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "mark.txt")
	git("commit", "-q", "-m", mark)
	return dir, git("rev-parse", "HEAD")
}

func commitImplements(t *testing.T, dbPath, sha string) bool {
	t.Helper()
	return commitRelation(t, dbPath, sha, decision.RelImplements)
}

func commitRelation(t *testing.T, dbPath, sha, relation string) bool {
	t.Helper()
	got, err := decision.Load(openStore(t, dbPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range got.Edges {
		if e.Relation == relation && e.From.Kind == decision.KindCommit && e.From.Ref == sha && e.To.Kind == decision.KindDecision && e.To.Ref == "exists-check" {
			return true
		}
	}
	return false
}
