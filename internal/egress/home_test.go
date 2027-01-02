//go:build unix

package egress

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func rewriteHomeDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "paul")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return home
}

func checkRewriteHome(t *testing.T, in, want string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"msg": in})
	if err != nil {
		t.Fatal(err)
	}
	out, err := RewriteHome(body)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["msg"] != want {
		t.Errorf("RewriteHome(%q) = %q, want %q", in, got["msg"], want)
	}
}

func TestRewriteHomeBeforeTrailingDots(t *testing.T) {
	home := rewriteHomeDir(t)
	checkRewriteHome(t, "in "+home+".", "in ~.")
	checkRewriteHome(t, "see "+home+". Next", "see ~. Next")
	checkRewriteHome(t, home+"...", "~...")
}

func TestRewriteHomeKeepsOtherNames(t *testing.T) {
	home := rewriteHomeDir(t)
	for _, s := range []string{home + ".bak/f", home + "x"} {
		checkRewriteHome(t, s, s)
	}
}
