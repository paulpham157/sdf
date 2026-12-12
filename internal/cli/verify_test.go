package cli_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/cli"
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

func TestVerifyTestOnlyFlip(t *testing.T) {
	t.Run("flipped failing test is green", func(t *testing.T) {
		repo, db := trustModule(t, 1)
		testPath := filepath.Join(repo, "p", "answer_test.go")
		b, err := os.ReadFile(testPath)
		if err != nil {
			t.Fatal(err)
		}
		updated := strings.Replace(string(b), "!= 1 {", "!= 0 {", 1)
		if updated == string(b) {
			t.Fatal("assertion not replaced")
		}
		if err := os.WriteFile(testPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, testPath)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 1 || got.stdout != "decision: active\ntrust: p/answer_test.go: green\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, testPath) != before {
			t.Fatal("answer_test.go was rewritten")
		}
	})
	t.Run("already passing test edit is unscored", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		testPath := filepath.Join(repo, "p", "answer_test.go")
		b, err := os.ReadFile(testPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(testPath, append(b, []byte("\n// still expects 0\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, testPath)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer_test.go: unscored\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, testPath) != before {
			t.Fatal("answer_test.go was rewritten")
		}
	})
	t.Run("production green stays when the test also changes", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		answer := filepath.Join(repo, "p", "answer.go")
		b, err := os.ReadFile(answer)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(answer, append(b, []byte("\nfunc Unused() int { return 1 }\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		testPath := filepath.Join(repo, "p", "answer_test.go")
		tb, err := os.ReadFile(testPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(testPath, append(tb, []byte("\n// comment\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		beforeGo := fileHash(t, answer)
		beforeTest := fileHash(t, testPath)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 1 || got.stdout != "decision: active\ntrust: p/answer.go: green\ntrust: p/answer_test.go: unscored\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, answer) != beforeGo || fileHash(t, testPath) != beforeTest {
			t.Fatal("working files were rewritten")
		}
	})
	t.Run("new untracked test that flips a failing package is green", func(t *testing.T) {
		repo, db := failingPackage(t)
		extra := filepath.Join(repo, "p", "extra_test.go")
		// passed is only in this untracked file, so HEAD does not compile
		// and this file is what makes go test exit 0. The overlay omits it.
		body := []byte("package p\n\nimport \"testing\"\n\nfunc passed() int { return 0 }\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer() != 0 {\n\t\tt.Fatal(Answer())\n\t}\n}\n")
		if err := os.WriteFile(extra, body, 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, extra)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 1 || got.stdout != "decision: active\ntrust: p/extra_test.go: green\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, extra) != before {
			t.Fatal("extra_test.go was rewritten")
		}
		if _, err := os.Stat(extra); err != nil {
			t.Fatal(err)
		}
	})
}

// failingPackage is an active decision whose HEAD package does not compile.
// answer.go calls passed, and no committed file defines it.
func failingPackage(t *testing.T) (repo, db string) {
	t.Helper()
	repo = t.TempDir()
	db = filepath.Join(t.TempDir(), "decisions.sqlite")
	if err := os.MkdirAll(filepath.Join(repo, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":      "module example.com/trust\n\ngo 1.26\n",
		"p/answer.go": "package p\n\nfunc Answer() int {\n\treturn passed()\n}\n",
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
	out := run(t, "decision", "add", "--db", db, "--id", "live", "--statement", "live", "--status", "decision", "--decided-by", "ada")
	if out.code != 0 {
		t.Fatalf("add live: %d %s", out.code, out.stderr)
	}
	return repo, db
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

// TestVerifyHelperProcess is the re-exec target for TestVerifyNeverMutatesTheFile.
// The parent starts this test binary with SDF_VERIFY_HELPER=1 and the sdf args after "--".
func TestVerifyHelperProcess(t *testing.T) {
	if os.Getenv("SDF_VERIFY_HELPER") != "1" {
		return
	}
	args := os.Args[1:]
	for i, a := range args {
		if a == "--" {
			os.Exit(cli.Main(args[i+1:]))
		}
	}
	os.Exit(2)
}

func TestVerifyNeverMutatesTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix signals")
	}
	t.Run("SIGTERM", func(t *testing.T) { verifyStopped(t, syscall.SIGTERM) })
	t.Run("SIGINT", func(t *testing.T) { verifyStopped(t, syscall.SIGINT) })
}

func verifyStopped(t *testing.T, sig syscall.Signal) {
	t.Helper()
	repo, db := trustModule(t, 1)
	answer := filepath.Join(repo, "p", "answer.go")
	insertLine(t, answer, "\treturn n\n", "\tn = 1")
	testSrc := "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestAnswer(t *testing.T) {\n\tif p := os.Getenv(\"SDF_VERIFY_MARKER\"); p != \"\" {\n\t\tif err := os.WriteFile(p, []byte(\"1\"), 0o644); err != nil {\n\t\t\tt.Fatal(err)\n\t\t}\n\t\ttime.Sleep(30 * time.Second)\n\t}\n\tif Answer() != 1 {\n\t\tt.Fatal(Answer())\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "p", "answer_test.go"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeSum := fileHash(t, answer)
	beforeMode := fileMode(t, answer)
	marker := filepath.Join(t.TempDir(), "marker")
	tmp := t.TempDir()

	cmd := exec.Command(os.Args[0], "-test.run=^TestVerifyHelperProcess$", "--", "verify", "--decision", "live", "--db", db)
	cmd.Dir = repo
	cmd.Env = mergeEnv("SDF_VERIFY_HELPER=1", "SDF_VERIFY_MARKER="+marker, "TMPDIR="+tmp)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.Process == nil {
			return
		}
		kids := procChildren(cmd.Process.Pid)
		_ = cmd.Process.Kill()
		for _, pid := range kids {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	})

	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("package test never started\nstdout %q\nstderr %q", stdout.String(), stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	started := time.Now()
	if fileHash(t, answer) != beforeSum {
		t.Errorf("mid-run: p/answer.go content changed")
	}
	if got := fileMode(t, answer); got != beforeMode {
		t.Errorf("mid-run: p/answer.go mode %v, want %v", got, beforeMode)
	}

	kids := procChildren(cmd.Process.Pid)
	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Errorf("process still running 5s after %s", sig)
		_ = cmd.Process.Kill()
		<-done
	}
	if elapsed := time.Since(started); elapsed >= 20*time.Second {
		t.Errorf("verify ran %s after the test started sleeping, want well under 30s", elapsed.Round(time.Millisecond))
	}
	if fileHash(t, answer) != beforeSum {
		t.Errorf("after exit: p/answer.go content changed")
	}
	if got := fileMode(t, answer); got != beforeMode {
		t.Errorf("after exit: p/answer.go mode %v, want %v", got, beforeMode)
	}
	for _, pid := range kids {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "sdf-verify") {
			t.Errorf("TMPDIR leftover %s", e.Name())
		}
	}
}

func TestVerifyRefusesSymlinks(t *testing.T) {
	t.Run("untracked", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		outside := t.TempDir()
		target := filepath.Join(outside, "b.go")
		body := []byte("package p\n\nfunc FromB() int { return 2 }\n")
		if err := os.WriteFile(target, body, 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(repo, "p", "link.go")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		before := fileHash(t, target)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: p/link.go: unscored\n" {
			t.Errorf("verify: %d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, target) != before {
			t.Errorf("outside file hash changed")
		}
	})
	t.Run("retargeted", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		outside := t.TempDir()
		first := filepath.Join(outside, "a.go")
		second := filepath.Join(outside, "b.go")
		aBody := []byte("package p\n\nfunc FromA() int { return 1 }\n")
		bBody := []byte("package p\n\nfunc FromB() int { return 2 }\n")
		if err := os.WriteFile(first, aBody, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(second, bBody, 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(repo, "p", "link.go")
		if err := os.Symlink(first, link); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		gitIn(t, repo, "add", "--", "p/link.go")
		gitIn(t, repo, "commit", "-q", "-m", "link")
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(second, link); err != nil {
			t.Fatal(err)
		}
		beforeA, beforeB := fileHash(t, first), fileHash(t, second)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: p/link.go: unscored\n" {
			t.Errorf("verify: %d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, first) != beforeA || fileHash(t, second) != beforeB {
			t.Errorf("outside file hash changed")
		}
	})
}

func TestVerifyUntrackedFile(t *testing.T) {
	const extraBody = "package p\n\nfunc Extra() int { return 2 }\n"
	t.Run("uncovered", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		extra := filepath.Join(repo, "p", "extra.go")
		if err := os.WriteFile(extra, []byte(extraBody), 0o644); err != nil {
			t.Fatal(err)
		}
		before, mode := fileHash(t, extra), fileMode(t, extra)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 1 || got.stdout != "decision: active\ntrust: p/extra.go: green\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, extra) != before || fileMode(t, extra) != mode {
			t.Fatal("p/extra.go changed")
		}
	})
	t.Run("needed", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		testSrc := "package p\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer() != 0 {\n\t\tt.Fatal(Answer())\n\t}\n\tif Extra() != 2 {\n\t\tt.Fatal(Extra())\n\t}\n}\n"
		if err := os.WriteFile(filepath.Join(repo, "p", "answer_test.go"), []byte(testSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, repo, "add", "--", "p/answer_test.go")
		gitIn(t, repo, "commit", "-q", "-m", "test calls Extra")
		extra := filepath.Join(repo, "p", "extra.go")
		if err := os.WriteFile(extra, []byte(extraBody), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, extra)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		// The fault is "package p" only, so Extra is undefined. go test
		// reports that as a build failure with no Test event, which is unscored.
		if got.code != 0 || got.stdout != "decision: active\ntrust: p/extra.go: unscored\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, extra) != before {
			t.Fatal("p/extra.go changed")
		}
	})
}

func TestVerifyBaselineAlreadyFails(t *testing.T) {
	repo, db := trustModule(t, 0)
	testSrc := "package p\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) {\n\tt.Fatal(\"baseline\")\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "p", "answer_test.go"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "--", "p/answer_test.go")
	gitIn(t, repo, "commit", "-q", "-m", "test always fails")
	answer := filepath.Join(repo, "p", "answer.go")
	insertLine(t, answer, "\treturn n\n", "\tn = 1")
	t.Chdir(repo)
	got := run(t, "verify", "--decision", "live", "--db", db)
	if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer.go: unscored\n" {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestVerifyBrokenWorkingTreeWithPassingFault(t *testing.T) {
	repo, db := trustModule(t, 0)
	answer := filepath.Join(repo, "p", "answer.go")
	insertLine(t, answer, "\treturn n\n", "\tn = 1")
	t.Chdir(repo)
	got := run(t, "verify", "--decision", "live", "--db", db)
	if got.code != 1 || got.stdout != "decision: active\ntrust: p/answer.go: green\n" {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestVerifyIgnoresForeignGitDir(t *testing.T) {
	repo, db := trustModule(t, 1)
	insertLine(t, filepath.Join(repo, "p", "answer.go"), "\treturn n\n", "\tn = 1")
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "q"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "q", "evil.go"), []byte("package q\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, other, "init", "-q", "-b", "main")
	gitIn(t, other, "add", "-A")
	gitIn(t, other, "commit", "-q", "-m", "base")
	if err := os.WriteFile(filepath.Join(other, "q", "evil.go"), []byte("package q\n\nfunc Evil() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		workTree bool
	}{
		{name: "GIT_DIR", workTree: false},
		{name: "GIT_DIR and GIT_WORK_TREE", workTree: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
			if tc.workTree {
				t.Setenv("GIT_WORK_TREE", other)
			}
			t.Chdir(repo)
			got := run(t, "verify", "--decision", "live", "--db", db)
			if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer.go: red\n" {
				t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
			}
		})
	}
}

func TestVerifyRepoConfigDoesNotRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	repo, db := trustModule(t, 0)
	hits := filepath.Join(t.TempDir(), "hits")
	writeHit := func(name, word, rest string) string {
		t.Helper()
		path := filepath.Join(repo, name)
		body := "#!/bin/sh\nprintf '" + word + "\\n' >> \"$SDF_VERIFY_HITS\"\n" + rest
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fsmon := writeHit("fsmon", "fsmonitor", "printf '2\\n/\\n'\n")
	filt := writeHit("filt", "filter", "cat\n")
	tconv := writeHit("tconv", "textconv", "cat\n")
	gitIn(t, repo, "config", "core.fsmonitor", fsmon)
	gitIn(t, repo, "config", "filter.evil.clean", filt)
	gitIn(t, repo, "config", "filter.evil.smudge", "cat")
	gitIn(t, repo, "config", "diff.evil.textconv", tconv)
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("* filter=evil diff=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README"), []byte("base\nchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	answer := filepath.Join(repo, "p", "answer.go")
	body, err := os.ReadFile(answer)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(answer, append(body, []byte("\nfunc Unused() int { return 1 }\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_VERIFY_HITS", hits)
	gitIn(t, repo, "diff", "HEAD", "--", "README")
	control, err := os.ReadFile(hits)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"fsmonitor", "filter", "textconv"} {
		if !strings.Contains(string(control), word) {
			t.Fatalf("setup did not run %s: %q", word, control)
		}
	}
	if err := os.WriteFile(hits, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	got := run(t, "verify", "--decision", "live", "--db", db)
	ran, err := os.ReadFile(hits)
	if err != nil {
		t.Fatal(err)
	}
	if len(ran) != 0 {
		t.Fatalf("repo programs ran: %q\nverify %d %q %q", ran, got.code, got.stdout, got.stderr)
	}
	if got.code != 1 || !strings.Contains(got.stdout, "trust: p/answer.go: green\n") || !strings.Contains(got.stdout, "trust: README: unscored\n") {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestVerifySetupFailsUnscored(t *testing.T) {
	repo2 := t.TempDir()
	for dir := repo2; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			t.Fatalf("go.mod reachable at %s", dir)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if err := os.MkdirAll(filepath.Join(repo2, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"p/answer.go":      "package p\n\nfunc Answer() int {\n\tn := 0\n\treturn n\n}\n",
		"p/answer_test.go": "package p\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer() != 0 {\n\t\tt.Fatal(Answer())\n\t}\n}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo2, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, repo2, "init", "-q", "-b", "main")
	gitIn(t, repo2, "add", "-A")
	gitIn(t, repo2, "commit", "-q", "-m", "base")
	insertLine(t, filepath.Join(repo2, "p", "answer.go"), "\treturn n\n", "\tn = 1")
	db := filepath.Join(t.TempDir(), "decisions.sqlite")
	if out := run(t, "decision", "add", "--db", db, "--id", "live", "--statement", "live", "--status", "decision", "--decided-by", "ada"); out.code != 0 {
		t.Fatalf("add: %d %s", out.code, out.stderr)
	}
	t.Chdir(repo2)
	got := run(t, "verify", "--decision", "live", "--db", db)
	if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer.go: unscored\n" {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestVerifyFromSubdirectory(t *testing.T) {
	t.Run("red", func(t *testing.T) {
		repo, db := trustModule(t, 1)
		insertLine(t, filepath.Join(repo, "p", "answer.go"), "\treturn n\n", "\tn = 1")
		t.Chdir(filepath.Join(repo, "p"))
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer.go: red\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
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
		t.Chdir(filepath.Join(repo, "p"))
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 1 || got.stdout != "decision: active\ntrust: p/answer.go: green\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
	})
	t.Run("untracked", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		extra := filepath.Join(repo, "p", "extra.go")
		if err := os.WriteFile(extra, []byte("package p\n\nfunc Extra() int { return 2 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(filepath.Join(repo, "p"))
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 1 || got.stdout != "decision: active\ntrust: p/extra.go: green\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
	})
}

func TestVerifyQuotesPaths(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	name := "evil\ndecision: active.txt"
	if err := os.WriteFile(filepath.Join(repo, name), []byte("x\n"), 0o644); err != nil {
		t.Skipf("filesystem refused a newline in a file name: %v", err)
	}
	t.Chdir(repo)
	got := run(t, "verify")
	lines := strings.Split(strings.TrimRight(got.stdout, "\n"), "\n")
	for i, line := range lines {
		if i > 0 && strings.HasPrefix(line, "decision:") {
			t.Fatalf("stdout line %d starts with %q\nfull: %q", i+1, line, got.stdout)
		}
	}
	want := "decision: missing\ntrust: " + strconv.Quote(name) + ": unscored\n"
	if got.stdout != want {
		t.Fatalf("stdout %q want %q stderr %q", got.stdout, want, got.stderr)
	}
}

func TestVerifyPlusPlusLines(t *testing.T) {
	repo, db := trustModule(t, 0)
	answer := filepath.Join(repo, "p", "answer.go")
	b, err := os.ReadFile(answer)
	if err != nil {
		t.Fatal(err)
	}
	extra := "\nfunc init() {\n\t_ = `\n++\n--\n`\n}\n"
	if err := os.WriteFile(answer, append(b, []byte(extra)...), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := gitIn(t, repo, "diff", "-U0", "--no-color", "--", "p/answer.go")
	if !strings.Contains(diff, "\n+++\n") || !strings.Contains(diff, "\n+--\n") {
		t.Fatalf("fixture diff missing lookalike lines:\n%s", diff)
	}
	t.Chdir(repo)
	got := run(t, "verify", "--decision", "live", "--db", db)
	if got.code != 1 || got.stdout != "decision: active\ntrust: p/answer.go: green\n" {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
}

// otherGOOS is a GOOS this process does not build, so a file constrained
// to it is outside the package build on every CI platform.
func otherGOOS() string {
	if runtime.GOOS == "windows" {
		return "linux"
	}
	return "windows"
}

// TestVerifyBuildConstraintExcluded scores a production Go file the current
// platform does not compile as unscored. A file the platform does compile
// stays red when a test catches the change.
func TestVerifyBuildConstraintExcluded(t *testing.T) {
	other := otherGOOS()
	t.Run("build line", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		name := "p/extra.go"
		body := "//go:build " + other + "\n\npackage p\n\nfunc extra() int { return 1 }\n"
		path := filepath.Join(repo, "p", "extra.go")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, repo, "add", "-A")
		gitIn(t, repo, "commit", "-q", "-m", "extra")
		if err := os.WriteFile(path, []byte(body+"func extra2() int { return 2 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, path)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: "+name+": unscored\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, path) != before {
			t.Fatal("extra.go was rewritten")
		}
	})
	t.Run("filename suffix", func(t *testing.T) {
		repo, db := trustModule(t, 0)
		name := "p/extra_" + other + ".go"
		body := "package p\n\nfunc extra() int { return 1 }\n"
		path := filepath.Join(repo, "p", "extra_"+other+".go")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, repo, "add", "-A")
		gitIn(t, repo, "commit", "-q", "-m", "extra")
		if err := os.WriteFile(path, []byte(body+"func extra2() int { return 2 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := fileHash(t, path)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: "+name+": unscored\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, path) != before {
			t.Fatal("constrained file was rewritten")
		}
	})
	t.Run("included constraint stays red", func(t *testing.T) {
		repo, db := trustModule(t, 1)
		name := "p/answer_" + runtime.GOOS + ".go"
		body := "package p\n\nfunc Answer() int {\n\tn := 0\n\treturn n\n}\n"
		path := filepath.Join(repo, "p", "answer_"+runtime.GOOS+".go")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(repo, "p", "answer.go")); err != nil {
			t.Fatal(err)
		}
		gitIn(t, repo, "add", "-A")
		gitIn(t, repo, "commit", "-q", "-m", "move answer")
		insertLine(t, path, "\treturn n\n", "\tn = 1")
		before := fileHash(t, path)
		t.Chdir(repo)
		got := run(t, "verify", "--decision", "live", "--db", db)
		if got.code != 0 || got.stdout != "decision: active\ntrust: "+name+": red\n" {
			t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
		}
		if fileHash(t, path) != before {
			t.Fatal("answer file was rewritten")
		}
	})
}

func TestVerifyDeletionOnly(t *testing.T) {
	repo, db := trustModule(t, 0)
	answer := filepath.Join(repo, "p", "answer.go")
	b, err := os.ReadFile(answer)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(b), "package p\n\nfunc Answer", "package p\nfunc Answer", 1)
	if updated == string(b) {
		t.Fatal("blank line not removed")
	}
	if err := os.WriteFile(answer, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	got := run(t, "verify", "--decision", "live", "--db", db)
	if got.code != 0 || got.stdout != "decision: active\ntrust: p/answer.go: unscored\n" {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
}

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()
}

func mergeEnv(extra ...string) []string {
	override := map[string]string{}
	var order []string
	for _, e := range extra {
		k, v, _ := strings.Cut(e, "=")
		if _, ok := override[k]; !ok {
			order = append(order, k)
		}
		override[k] = v
	}
	var out []string
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if _, ok := override[k]; ok {
			continue
		}
		out = append(out, e)
	}
	for _, k := range order {
		out = append(out, k+"="+override[k])
	}
	return out
}

func procChildren(pid int) []int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid))
	if err != nil {
		return nil
	}
	var out []int
	for _, f := range strings.Fields(string(b)) {
		n, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
		out = append(out, n)
		out = append(out, procChildren(n)...)
	}
	return out
}

func TestVerifyDoesNotScoreItsOwnDatabaseSidecars(t *testing.T) {
	repo, _ := trustModule(t, 0)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*.sqlite\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "ignore db")
	db := filepath.Join(repo, "sdf-telemetry.sqlite")
	if out := run(t, "decision", "add", "--db", db, "--id", "live", "--statement", "live", "--status", "decision", "--decided-by", "ada"); out.code != 0 {
		t.Fatalf("add: %d %s", out.code, out.stderr)
	}
	if status := gitIn(t, repo, "status", "--short"); status != "" {
		t.Fatalf("tree is not clean before verify: %q", status)
	}
	t.Chdir(repo)
	got := run(t, "verify", "--decision", "live", "--db", db)
	if got.code != 0 || got.stdout != "decision: active\n" {
		t.Fatalf("%d %q %q", got.code, got.stdout, got.stderr)
	}
}
