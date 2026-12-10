package cli_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func trustModule(t *testing.T, want int) (repo, db string) {
	t.Helper()
	repo = t.TempDir()
	db = filepath.Join(t.TempDir(), "decisions.sqlite")
	if err := os.MkdirAll(filepath.Join(repo, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":           "module example.com/trust\n\ngo 1.26\n",
		"README":           "base\n",
		"p/answer.go":      "package p\n\nfunc Answer() int {\n\tn := 0\n\treturn n\n}\n",
		"p/answer_test.go": fmt.Sprintf("package p\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer() != %d {\n\t\tt.Fatal(Answer())\n\t}\n}\n", want),
	}
	for name, body := range files {
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	for _, spec := range []struct{ id, status string }{
		{"live", "decision"},
		{"guess", "hypothesis"},
		{"old", "decision"},
		{"aged", "decision"},
		{"newer", "decision"},
	} {
		out := run(t, "decision", "add", "--db", db, "--id", spec.id, "--statement", spec.id, "--status", spec.status, "--decided-by", "ada")
		if out.code != 0 {
			t.Fatalf("add %s: %d %s", spec.id, out.code, out.stderr)
		}
	}
	if out := run(t, "decision", "retract", "--db", db, "--id", "old", "--reason", "replaced"); out.code != 0 {
		t.Fatalf("retract: %d %s", out.code, out.stderr)
	}
	if out := run(t, "decision", "link", "--db", db, "--relation", "supersedes", "--from", "decision:newer", "--to", "decision:aged"); out.code != 0 {
		t.Fatalf("link: %d %s", out.code, out.stderr)
	}
	return repo, db
}

func insertLine(t *testing.T, path, needle, extra string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), needle) {
		t.Fatalf("missing %q in %s", needle, path)
	}
	updated := strings.Replace(string(b), needle, extra+"\n"+needle, 1)
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func TestVerifyDecisionAndTrust(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "nosuch", "--db", db)
		if got.code != 1 || got.stdout != "decision: missing\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
	})
	t.Run("omitted flag", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		t.Chdir(repo)
		got := run(t, "verify", "--db", db)
		if got.code != 1 || got.stdout != "decision: missing\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
	})
	t.Run("inactive", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		t.Chdir(repo)
		for _, id := range []string{"guess", "old", "aged"} {
			got := run(t, "verify", "--decision", id, "--db", db)
			if got.code != 1 || got.stdout != "decision: inactive\n" {
				t.Fatalf("%s: %d %q %q", id, got.code, got.stdout, got.stderr)
			}
		}
	})
	t.Run("red", func(t *testing.T) {
		repo, db := trustModule(t, 1)
		answer := filepath.Join(repo, "p", "answer.go")
		insertLine(t, answer, "\treturn n\n", "\tn = 1")
		before := fileHash(t, answer)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer.go: red\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, answer) != before {
			t.Fatal("answer.go was not restored")
		}
	})
	t.Run("green", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		answer := filepath.Join(repo, "p", "answer.go")
		b, err := os.ReadFile(answer)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(answer, append(b, []byte("\nfunc Unused() int { return 1 }\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, answer)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 1 || got.stdout != "decision: active\ntrust: p/answer.go: green\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, answer) != before {
			t.Fatal("answer.go was not restored")
		}
	})
	t.Run("unscored text", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		readme := filepath.Join(repo, "README")
		if err := os.WriteFile(readme, []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, readme)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: README: unscored\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, readme) != before {
			t.Fatal("README was not restored")
		}
	})
	t.Run("unscored compile", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		answer := filepath.Join(repo, "p", "answer.go")
		b, err := os.ReadFile(answer)
		if err != nil {
			t.Fatal(err)
		}
		updated := strings.Replace(string(b), "\treturn n\n", "\treturn n + 0\n", 1)
		if updated == string(b) {
			t.Fatal("return line not replaced")
		}
		if err := os.WriteFile(answer, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, answer)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer.go: unscored\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, answer) != before {
			t.Fatal("answer.go was not restored")
		}
	})
}

func TestVerifyRejectsTheOldForm(t *testing.T) {
	repo, db := trustModule(t, 0)
	t.Chdir(repo)
	got := run(t, "verify", "0123abcd", "--task", "acc", "--db", db)
	if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "working tree") || !strings.Contains(got.stderr, "--decision") {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
	if strings.Contains(got.stderr, "verdict") {
		t.Fatalf("old form ran the exam: %q", got.stderr)
	}
}
