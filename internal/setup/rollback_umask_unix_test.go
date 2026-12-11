//go:build unix

package setup

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func useUmask(t *testing.T, mask int) {
	t.Helper()
	prev := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(prev) })
}

// writePerm creates path at mode. WriteFile applies the process umask, so
// the Chmod is what makes the mode actually 0644 under umask 0077.
func writePerm(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertPerm(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if info.Mode().Perm() != mode {
		t.Errorf("%s mode %04o, want %04o", path, info.Mode().Perm(), mode)
	}
}

func TestRollbackKeepsFileModeUnderUmask(t *testing.T) {
	useUmask(t, 0o077)
	writes := map[string]func(*testing.T, Request){
		"backup set": func(t *testing.T, req Request) {
			if _, err := Run(req); err != nil {
				t.Fatal(err)
			}
		},
		"legacy sdf-bak": func(t *testing.T, req Request) { legacyWrite(t, req) },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			t.Run("grok config", func(t *testing.T) {
				clearGrokEnv(t)
				home := t.TempDir()
				config := filepath.Join(home, ".grok", "config.toml")
				original := "model = \"keep\"\n"
				writePerm(t, config, original, 0o644)
				write(t, homeReq("grok", home, true))
				if _, err := Rollback(homeReq("grok", home, false)); err != nil {
					t.Fatal(err)
				}
				if got := mustReadString(t, config); got != original {
					t.Fatalf("config = %q", got)
				}
				assertPerm(t, config, 0o644)
			})

			t.Run("qwen settings", func(t *testing.T) {
				clearQwenEnv(t)
				home := t.TempDir()
				path := filepath.Join(home, ".qwen", "settings.json")
				original := "{\"theme\":\"keep\"}\n"
				writePerm(t, path, original, 0o644)
				write(t, qwenRequest(home, true))
				if _, err := Rollback(qwenRequest(home, false)); err != nil {
					t.Fatal(err)
				}
				if got := mustReadString(t, path); got != original {
					t.Fatalf("settings = %q", got)
				}
				assertPerm(t, path, 0o644)
			})
		})
	}
}

func TestFailedWriteUndoKeepsFileModeUnderUmask(t *testing.T) {
	useUmask(t, 0o077)
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, ".grok")
	config := filepath.Join(grokHome, "config.toml")
	original := "model = \"keep\"\n"
	writePerm(t, config, original, 0o644)
	failRenameOn(t, "sdf-session.json")
	_, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatal(err)
	}
	if got := mustReadString(t, config); got != original {
		t.Fatalf("config = %q", got)
	}
	assertPerm(t, config, 0o644)
}
