package cli_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulpham157/sdf/tests/authkit"
)

// serverAuth gives sdf-server a fresh HOME and one admin token. It returns
// the token and the default store that token lives in.
func serverAuth(t *testing.T) (token, db string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SDF_DB", "")
	db = authkit.DefaultDB(home)
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		t.Fatal(err)
	}
	out := run(t, "token", "create", "--kind", "a", "--user", "tester")
	if out.code != 0 {
		t.Fatalf("sdf token create: %d %s", out.code, out.stderr)
	}
	token, err := authkit.FindToken(out.stdout)
	if err != nil {
		t.Fatal(err)
	}
	return token, db
}

func serverUIGet(t *testing.T, base, token, path string) (int, string) {
	t.Helper()
	c, err := authkit.UIClient(base, token, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}
