//go:build unix

package decision

import (
	"os"
	"os/exec"
	"path/filepath"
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
