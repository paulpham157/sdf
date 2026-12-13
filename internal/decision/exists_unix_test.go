//go:build unix

package decision

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/record"
	"golang.org/x/sys/unix"
)

func TestAutoLinkSkipsExistsWhenNoEdgeIsWritten(t *testing.T) {
	dir := fifoCheckout(t)
	db := openDecisionDB(t)
	rec := record.Record{
		Signal: "logs",
		Name:   record.Str("sdf.git.commit"),
		Attributes: map[string]any{
			"vcs.ref.head.revision": "abababababababababababababababababababab",
			"sdf.git.repo":          dir,
		},
		Resource: map[string]any{},
	}
	start := time.Now()
	if err := AutoLinkGitCommits(db, []record.Record{rec}, nil); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("exists check ran with no edge to write: %s", elapsed)
	}
	g, err := Load(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Edges) != 0 {
		t.Fatalf("edges %+v", g.Edges)
	}
}

func fifoCheckout(t *testing.T) string {
	t.Helper()
	dir, _ := testRepo(t)
	head := filepath.Join(dir, ".git", "HEAD")
	if err := os.Remove(head); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(head, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCommitExistsTimesOutOnAFIFOHead(t *testing.T) {
	dir := fifoCheckout(t)
	start := time.Now()
	err := CommitExists(dir, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("elapsed %s err %v", elapsed, err)
	}
	if elapsed < time.Second || elapsed > 6*time.Second {
		t.Fatalf("timeout was %s (%v)", elapsed, err)
	}
	if out, lookErr := exec.Command("pgrep", "-af", "cat-file").CombinedOutput(); lookErr == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, dir) && strings.Contains(line, "cat-file") {
				t.Fatalf("orphaned git: %s", line)
			}
		}
	}
}

func TestGitInCheckoutKeepsWaitDelayInsideTheDeadline(t *testing.T) {
	bin := t.TempDir()
	pidPath := filepath.Join(bin, "pid")
	wrapper := filepath.Join(bin, "git")
	// sleep ignores the git arguments and holds the pipes until WaitDelay.
	script := "#!/bin/sh\necho $$ > \"$GIT_PID_FILE\"\nexec sleep 30\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_PID_FILE", pidPath)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	const budget = 800 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	start := time.Now()
	_, _, err := gitInCheckout(ctx, dir, "cat-file", "-t", "--end-of-options", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("elapsed %s, git returned success", elapsed)
	}
	// WaitDelay is reserved, so the process is killed before the deadline
	// (about budget-500ms), not at the deadline and not deadline+WaitDelay.
	if elapsed > 700*time.Millisecond {
		t.Fatalf("git ran %s; the command used the whole deadline or the pipe wait past it", elapsed)
	}
	assertGitChildGone(t, pidPath)

	shortPid := filepath.Join(bin, "short-pid")
	t.Setenv("GIT_PID_FILE", shortPid)
	ctx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, _, err = gitInCheckout(ctx, dir, "cat-file", "-t", "--end-of-options", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err == nil {
		t.Fatal("short deadline ran git")
	}
	if _, statErr := os.Stat(shortPid); !os.IsNotExist(statErr) {
		t.Fatalf("deadline shorter than WaitDelay started git: %v", statErr)
	}
	if time.Since(start) > 400*time.Millisecond {
		t.Fatalf("skipped git still waited %s", time.Since(start))
	}
}

func assertGitChildGone(t *testing.T, pidPath string) {
	t.Helper()
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Kill(pid, 0); err == nil {
		t.Fatalf("pid %d still running", pid)
	}
}
