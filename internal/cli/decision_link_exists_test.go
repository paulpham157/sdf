package cli_test

import (
	"fmt"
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
		if !commitExistsManual(t, dbPath, shaA) {
			t.Fatal("verified link did not store exists=true from a manual check")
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
	g := gitCmd(t, dir)
	g("init", "-q", "-b", "main")
	g("config", "user.email", "sdf@example.invalid")
	g("config", "user.name", "sdf")
	if err := os.WriteFile(filepath.Join(dir, "mark.txt"), []byte(mark+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g("add", "mark.txt")
	g("commit", "-q", "-m", mark)
	return dir, g("rev-parse", "HEAD")
}

func TestDecisionLinkRejectsBlobTreeAndTag(t *testing.T) {
	dir := t.TempDir()
	g := gitCmd(t, dir)
	g("init", "-q", "-b", "main")
	g("config", "user.email", "sdf@example.invalid")
	g("config", "user.name", "sdf")
	if err := os.WriteFile(filepath.Join(dir, "mark.txt"), []byte("blob\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g("add", "mark.txt")
	g("commit", "-q", "-m", "commit")
	commit := g("rev-parse", "HEAD")
	blob := g("hash-object", "mark.txt")
	tree := g("rev-parse", "HEAD^{tree}")
	g("tag", "-a", "-m", "annotated", "ann")
	tag := g("rev-parse", "ann")
	if tag == commit || blob == commit || tree == commit {
		t.Fatalf("objects did not differ commit=%s blob=%s tree=%s tag=%s", commit, blob, tree, tag)
	}

	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "Only a commit object can be linked.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}
	for _, tc := range []struct{ name, sha string }{
		{"blob", blob},
		{"tree", tree},
		{"tag", tag},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := run(t, "decision", "link", "--db", dbPath, "--repo", dir,
				"--relation", "implements", "--from", "commit:"+tc.sha, "--to", "decision:exists-check")
			if out.code == 0 {
				t.Fatalf("linked a %s as a commit: %q", tc.name, out.stderr)
			}
			if commitImplements(t, dbPath, tc.sha) {
				t.Fatalf("stored an implements edge for a %s", tc.name)
			}
		})
	}
	out := run(t, "decision", "link", "--db", dbPath, "--repo", dir,
		"--relation", "implements", "--from", "commit:"+commit, "--to", "decision:exists-check")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("commit: %d %q", out.code, out.stderr)
	}
	if !commitImplements(t, dbPath, commit) {
		t.Fatal("commit object was not linked")
	}
}

func TestDecisionLinkPromisorMissingSHADoesNotFetch(t *testing.T) {
	_, sha := emptyCommitRepo(t, "promisor-full")
	marker := filepath.Join(t.TempDir(), "fetched")
	script := filepath.Join(t.TempDir(), "promisor.sh")
	if strings.Contains(marker, "'") || strings.Contains(script, "'") {
		t.Fatal("temp path has a quote")
	}
	// Contacting this promisor writes the marker. The link must not contact it.
	body := "#!/bin/sh\nprintf x > '" + marker + "'\nexit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	part := t.TempDir()
	g := gitCmd(t, part)
	g("init", "-q", "-b", "main")
	g("config", "extensions.partialClone", "origin")
	g("config", "remote.origin.url", "ext::"+script)
	g("config", "remote.origin.promisor", "true")
	g("config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	g("config", "protocol.ext.allow", "always")

	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "Do not fetch a missing commit.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}
	out := run(t, "decision", "link", "--db", dbPath, "--repo", part,
		"--relation", "implements", "--from", "commit:"+sha, "--to", "decision:exists-check")
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("promisor remote was contacted\nexit %d\n%s", out.code, out.stderr)
	}
	if out.code == 0 {
		t.Fatalf("linked a missing promisor SHA\n%s", out.stderr)
	}
	if commitImplements(t, dbPath, sha) {
		t.Fatal("stored an edge for a SHA the checkout does not have")
	}
}

func TestDecisionLinkDubiousOwnership(t *testing.T) {
	repo, sha := emptyCommitRepo(t, "owned")
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "Do not read a checkout git refuses.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitconfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	want := "checkout is owned by another user; git refuses it (safe.directory)"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"repo", []string{"--repo", repo}},
		{"cwd", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "cwd" {
				t.Chdir(repo)
			}
			args := []string{"decision", "link", "--db", dbPath, "--relation", "implements",
				"--from", "commit:" + sha, "--to", "decision:exists-check"}
			args = append(args, tc.args...)
			out := run(t, args...)
			if out.code == 0 || !strings.Contains(out.stderr, want) {
				t.Fatalf("%d %q\nwant %s", out.code, out.stderr, want)
			}
			if commitImplements(t, dbPath, sha) {
				t.Fatal("stored an edge")
			}
		})
	}
}

func TestDecisionLinkDubiousCwdDoesNotVetoTelemetry(t *testing.T) {
	repo, _ := emptyCommitRepo(t, "owned-cwd")
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "Telemetry still links when the cwd is not a readable checkout.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}
	db := openStore(t, dbPath)
	if _, err := db.Insert([]record.Record{{
		Signal:     "logs",
		Name:       record.Str("sdf.git.commit"),
		Attributes: map[string]any{"vcs.ref.head.revision": deadbeefSHA},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitconfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	t.Chdir(repo)
	out := run(t, "decision", "link", "--db", dbPath, "--relation", "implements",
		"--from", "commit:"+deadbeefSHA, "--to", "decision:exists-check")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
	if !commitImplements(t, dbPath, deadbeefSHA) {
		t.Fatal("telemetry-known SHA was not linked")
	}
}

// A dubious checkout passed with --repo stays closed even when telemetry
// already names the SHA: only the current directory is a guess.
func TestDecisionLinkDubiousRepoFlagFailsClosedEvenWithTelemetry(t *testing.T) {
	repo, _ := emptyCommitRepo(t, "owned-repo")
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "A --repo checkout git refuses is an error.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}
	db := openStore(t, dbPath)
	if _, err := db.Insert([]record.Record{{
		Signal:     "logs",
		Name:       record.Str("sdf.git.commit"),
		Attributes: map[string]any{"vcs.ref.head.revision": deadbeefSHA},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	dubiousOwnerEnv(t)
	out := run(t, "decision", "link", "--db", dbPath, "--repo", repo, "--relation", "implements",
		"--from", "commit:"+deadbeefSHA, "--to", "decision:exists-check")
	if out.code == 0 || !strings.Contains(out.stderr, dubiousOwnerMessage) {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
	if commitImplements(t, dbPath, deadbeefSHA) {
		t.Fatal("stored an edge from a checkout git refuses")
	}
}

// A current directory that was removed is not a reason to reject a SHA
// telemetry already named.
func TestDecisionLinkRemovedCwdDoesNotVetoTelemetry(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "Telemetry still links from a removed directory.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}
	db := openStore(t, dbPath)
	if _, err := db.Insert([]record.Record{{
		Signal:     "logs",
		Name:       record.Str("sdf.git.commit"),
		Attributes: map[string]any{"vcs.ref.head.revision": deadbeefSHA},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	out := run(t, "decision", "link", "--db", dbPath, "--relation", "implements",
		"--from", "commit:"+deadbeefSHA, "--to", "decision:exists-check")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
	if !commitImplements(t, dbPath, deadbeefSHA) {
		t.Fatal("telemetry-known SHA was not linked")
	}
}

func dubiousOwnerEnv(t *testing.T) {
	t.Helper()
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitconfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
}

const dubiousOwnerMessage = "checkout is owned by another user; git refuses it (safe.directory)"

func TestDecisionLinkSHA256RequiresTheFullID(t *testing.T) {
	dir := t.TempDir()
	if _, err := gitRun(dir, "init", "-q", "--object-format=sha256", "-b", "main"); err != nil {
		t.Skipf("sha256 repositories are not available: %v", err)
	}
	g := gitCmd(t, dir)
	g("config", "user.email", "sdf@example.invalid")
	g("config", "user.name", "sdf")
	if err := os.WriteFile(filepath.Join(dir, "mark.txt"), []byte("sha256\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g("add", "mark.txt")
	g("commit", "-q", "-m", "sha256")
	full := g("rev-parse", "HEAD")
	if len(full) != 64 {
		t.Fatalf("sha256 id length %d: %s", len(full), full)
	}
	prefix := full[:40]

	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", dbPath, "--id", "exists-check",
		"--statement", "Link the full sha256 id only.", "--status", "decision"); out.code != 0 {
		t.Fatal(out.stderr)
	}
	short := run(t, "decision", "link", "--db", dbPath, "--repo", dir,
		"--relation", "implements", "--from", "commit:"+prefix, "--to", "decision:exists-check")
	if short.code == 0 {
		t.Fatalf("expanded a 40-hex prefix of a sha256 id\n%s", short.stderr)
	}
	if strings.Contains(short.stderr, full) {
		t.Fatalf("error expanded the prefix to %s\n%s", full, short.stderr)
	}
	if commitImplements(t, dbPath, prefix) || commitImplements(t, dbPath, full) {
		t.Fatal("stored an edge for an abbreviated sha256 id")
	}
	out := run(t, "decision", "link", "--db", dbPath, "--repo", dir,
		"--relation", "implements", "--from", "commit:"+full, "--to", "decision:exists-check")
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("full id: %d %q", out.code, out.stderr)
	}
	if !commitImplements(t, dbPath, full) {
		t.Fatal("full sha256 id was not linked")
	}
}

func gitRun(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=sdf",
		"GIT_AUTHOR_EMAIL=sdf@example.invalid",
		"GIT_COMMITTER_NAME=sdf",
		"GIT_COMMITTER_EMAIL=sdf@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func gitCmd(t *testing.T, dir string) func(args ...string) string {
	t.Helper()
	return func(args ...string) string {
		t.Helper()
		out, err := gitRun(dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
}

func commitExistsManual(t *testing.T, dbPath, sha string) bool {
	t.Helper()
	got, err := decision.Load(openStore(t, dbPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range got.Edges {
		if e.Relation == decision.RelImplements && e.From.Kind == decision.KindCommit && e.From.Ref == sha && e.Exists != nil && *e.Exists && e.ExistsSource == decision.ExistsSourceManual {
			return true
		}
	}
	return false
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
