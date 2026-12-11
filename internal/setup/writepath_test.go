package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/backup"
)

// The read-only tests use mode 0400. A non-root user cannot open that file
// for writing; root can, so checkWritable also refuses a file with no write
// bit at all. Both paths run here whatever the test user is.

func endpoint() Endpoint { return Endpoint{Host: "127.0.0.1", HTTPPort: 4318, GRPCPort: 4317} }

func writeFileMode(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func mustReadString(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func assertUntouched(t *testing.T, path, body string) {
	t.Helper()
	if got := mustReadString(t, path); got != body {
		t.Fatalf("%s changed: %s", path, got)
	}
	backups, _ := filepath.Glob(path + ".sdf-bak*")
	if len(backups) != 0 {
		t.Fatalf("backup written for a refused file: %v", backups)
	}
}

func TestReadOnlySettingsAreRefused(t *testing.T) {
	cases := []struct {
		agent string
		file  func(home string) string
	}{
		{"qwen", func(h string) string { return filepath.Join(h, ".qwen", "settings.json") }},
		{"claude-code", func(h string) string { return filepath.Join(h, ".claude", "settings.json") }},
		{"pi", func(h string) string { return filepath.Join(h, ".pi", "settings.json") }},
		{"codex", func(h string) string { return filepath.Join(h, ".codex", "config.toml") }},
	}
	for _, tc := range cases {
		t.Run(tc.agent, func(t *testing.T) {
			home := t.TempDir()
			path := tc.file(home)
			body := "{}\n"
			if tc.agent == "codex" {
				body = "model = \"o3\"\n"
			}
			writeFileMode(t, path, body, 0o400)
			req := Request{Agent: tc.agent, Home: home, ProjectDir: home, CodexHome: filepath.Join(home, ".codex"), Write: true, Endpoint: endpoint()}
			_, err := Run(req)
			if err == nil || !strings.Contains(err.Error(), "read-only") {
				t.Fatalf("want a read-only error, got %v", err)
			}
			assertUntouched(t, path, body)
			assertNoSets(t, home)
			if info, _ := os.Stat(path); info.Mode().Perm() != 0o400 {
				t.Fatalf("mode changed to %v", info.Mode())
			}
		})
	}
}

func TestReadOnlySecondFileLeavesTheFirstAlone(t *testing.T) {
	t.Run("pi extension", func(t *testing.T) {
		home := t.TempDir()
		settings := filepath.Join(home, ".pi", "settings.json")
		writeFileMode(t, settings, "{}\n", 0o600)
		ext := filepath.Join(home, ".pi", "extensions", "sdf-session.js")
		writeFileMode(t, ext, "// old\n", 0o400)
		_, err := Run(Request{Agent: "pi", Home: home, ProjectDir: home, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatal(err)
		}
		assertUntouched(t, settings, "{}\n")
		assertUntouched(t, ext, "// old\n")
		assertNoSets(t, home)
	})
	t.Run("codex hooks.json", func(t *testing.T) {
		home := t.TempDir()
		config := filepath.Join(home, ".codex", "config.toml")
		writeFileMode(t, config, "model = \"o3\"\n", 0o600)
		hooks := filepath.Join(home, ".codex", "hooks.json")
		writeFileMode(t, hooks, "{}\n", 0o400)
		_, err := Run(Request{Agent: "codex", Home: home, CodexHome: filepath.Join(home, ".codex"), Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatal(err)
		}
		assertUntouched(t, config, "model = \"o3\"\n")
		assertUntouched(t, hooks, "{}\n")
		assertNoSets(t, home)
	})
}

func TestUnwritableForThisUserIsRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can open any file for writing; the read-only tests cover root")
	}
	home := t.TempDir()
	path := filepath.Join(home, ".qwen", "settings.json")
	// Group and other may write, the owner may not: the mode-bit check
	// passes, and the write-only open is what refuses it.
	writeFileMode(t, path, "{}\n", 0o466)
	_, err := Run(qwenRequest(home, true))
	if err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Fatal(err)
	}
	assertUntouched(t, path, "{}\n")
	assertNoSets(t, home)
}

func TestDanglingSymlinkCreatesItsTarget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dotfiles := filepath.Join(home, "dotfiles", "qwen")
	if err := os.MkdirAll(dotfiles, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".qwen", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// Relative, like GNU stow makes them, and the target does not exist yet.
	if err := os.Symlink(filepath.Join("..", "dotfiles", "qwen", "settings.json"), path); err != nil {
		t.Fatal(err)
	}
	res, err := Run(qwenRequest(home, true))
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced", err)
	}
	created := filepath.Join(dotfiles, "settings.json")
	if text := mustReadString(t, created); !strings.Contains(text, `"enabled": true`) {
		t.Fatal(text)
	}
	if info, _ := os.Stat(created); info.Mode().Perm() != 0o600 {
		t.Fatalf("new target mode %v", info.Mode())
	}
	if backups, _ := filepath.Glob(path + ".sdf-bak*"); len(backups) != 0 {
		t.Fatal(backups)
	}
}

// failRenameOn makes the rename onto base fail and lets every other write
// through, including the backup set and the undo of an earlier file.
func failRenameOn(t *testing.T, base string) {
	t.Helper()
	failRenames(t, func(old, new string) error {
		if filepath.Base(new) == base {
			return errors.New("disk full")
		}
		return os.Rename(old, new)
	})
}

func TestInitWriteUndoesEarlierFileWhenLaterFileFails(t *testing.T) {
	t.Run("grok created config is removed", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		grokHome := filepath.Join(home, ".grok")
		config := filepath.Join(grokHome, "config.toml")
		hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
		failRenameOn(t, "sdf-session.json")
		_, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		if _, statErr := os.Stat(config); !os.IsNotExist(statErr) {
			t.Fatalf("created config.toml left behind: %v", statErr)
		}
		if _, statErr := os.Stat(hook); !os.IsNotExist(statErr) {
			t.Fatalf("hook left behind: %v", statErr)
		}
		if backups, _ := filepath.Glob(config + ".sdf-bak*"); len(backups) != 0 {
			t.Fatal(backups)
		}
		assertNoSets(t, home)
	})

	t.Run("grok overwritten config restores this run's backup", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		grokHome := filepath.Join(home, ".grok")
		config := filepath.Join(grokHome, "config.toml")
		original := "model = \"grok-4\"\n"
		writeFileMode(t, config, original, 0o640)
		older := config + ".sdf-bak"
		if err := os.WriteFile(older, []byte("older\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		failRenameOn(t, "sdf-session.json")
		_, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		if got := mustReadString(t, config); got != original {
			t.Fatalf("config = %q", got)
		}
		if info, _ := os.Stat(config); info.Mode().Perm() != 0o640 {
			t.Fatalf("mode %v", info.Mode())
		}
		if got := mustReadString(t, older); got != "older\n" {
			t.Fatalf("older backup = %q", got)
		}
		if backups, _ := filepath.Glob(config + ".sdf-bak.*"); len(backups) != 0 {
			t.Fatalf("this run's backup left behind: %v", backups)
		}
		if _, statErr := os.Stat(filepath.Join(grokHome, "hooks", "sdf-session.json")); !os.IsNotExist(statErr) {
			t.Fatal("hook left behind", statErr)
		}
		if _, statErr := os.Stat(filepath.Join(grokHome, "hooks")); !os.IsNotExist(statErr) {
			t.Fatal("hooks directory left behind", statErr)
		}
		assertNoSets(t, home)
	})

	t.Run("grok existing telemetry writes only the hook", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		grokHome := filepath.Join(home, ".grok")
		config := filepath.Join(grokHome, "config.toml")
		body := "[telemetry]\notel_enabled = false\n"
		writeFileMode(t, config, body, 0o600)
		failRenameOn(t, "sdf-session.json")
		_, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		assertUntouched(t, config, body)
		if backups, _ := filepath.Glob(config + ".sdf-bak*"); len(backups) != 0 {
			t.Fatal(backups)
		}
	})

	t.Run("codex created config is removed", func(t *testing.T) {
		home := t.TempDir()
		codexHome := filepath.Join(home, ".codex")
		config := filepath.Join(codexHome, "config.toml")
		failRenameOn(t, "hooks.json")
		_, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		if _, statErr := os.Stat(config); !os.IsNotExist(statErr) {
			t.Fatalf("created config.toml left behind: %v", statErr)
		}
		if _, statErr := os.Stat(codexHome); !os.IsNotExist(statErr) {
			t.Fatalf("created %s left behind: %v", codexHome, statErr)
		}
		assertNoSets(t, home)
	})

	t.Run("codex overwritten config restores this run's backup", func(t *testing.T) {
		home := t.TempDir()
		codexHome := filepath.Join(home, ".codex")
		config := filepath.Join(codexHome, "config.toml")
		original := "model = \"o3\"\n"
		writeFileMode(t, config, original, 0o640)
		older := config + ".sdf-bak"
		if err := os.WriteFile(older, []byte("older\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		failRenameOn(t, "hooks.json")
		_, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		if got := mustReadString(t, config); got != original {
			t.Fatalf("config = %q", got)
		}
		if got := mustReadString(t, older); got != "older\n" {
			t.Fatalf("older backup = %q", got)
		}
		if backups, _ := filepath.Glob(config + ".sdf-bak.*"); len(backups) != 0 {
			t.Fatal(backups)
		}
		assertNoSets(t, home)
	})

	t.Run("pi created settings are removed", func(t *testing.T) {
		home := t.TempDir()
		dir := t.TempDir()
		settings := filepath.Join(dir, ".pi", "settings.json")
		failRenameOn(t, "sdf-session.js")
		_, err := Run(Request{Agent: "pi", Home: home, ProjectDir: dir, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		if _, statErr := os.Stat(settings); !os.IsNotExist(statErr) {
			t.Fatalf("created settings.json left behind: %v", statErr)
		}
		if _, statErr := os.Stat(filepath.Join(dir, ".pi", "extensions", "sdf-session.js")); !os.IsNotExist(statErr) {
			t.Fatal("extension left behind", statErr)
		}
	})

	t.Run("pi overwritten settings restore this run's backup", func(t *testing.T) {
		home := t.TempDir()
		dir := t.TempDir()
		settings := filepath.Join(dir, ".pi", "settings.json")
		original := "{\"theme\":\"x\"}\n"
		writeFileMode(t, settings, original, 0o644)
		older := settings + ".sdf-bak"
		if err := os.WriteFile(older, []byte("older\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		failRenameOn(t, "sdf-session.js")
		_, err := Run(Request{Agent: "pi", Home: home, ProjectDir: dir, Write: true, Endpoint: endpoint()})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal(err)
		}
		if got := mustReadString(t, settings); got != original {
			t.Fatalf("settings = %q", got)
		}
		if info, _ := os.Stat(settings); info.Mode().Perm() != 0o644 {
			t.Fatalf("mode %v", info.Mode())
		}
		if got := mustReadString(t, older); got != "older\n" {
			t.Fatalf("older backup = %q", got)
		}
		if backups, _ := filepath.Glob(settings + ".sdf-bak.*"); len(backups) != 0 {
			t.Fatal(backups)
		}
		assertNoSets(t, home)
	})
}

func TestCodexConfigWriteIsAtomicAndCleansUp(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, ".codex")
	config := filepath.Join(codexHome, "config.toml")
	original := "model = \"o3\"\n"
	writeFileMode(t, config, original, 0o640)
	failRenames(t, func(string, string) error { return errors.New("disk full") })
	req := Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatal(err)
	}
	assertUntouched(t, config, original)
	entries, _ := os.ReadDir(codexHome)
	if len(entries) != 1 {
		t.Fatalf("leftovers: %v", entries)
	}
	assertNoSets(t, home)
	backup.RenameFile = os.Rename
	res, err := Run(req)
	if err != nil || !strings.Contains(res.Text, "wrote "+config) {
		t.Fatal(err, res.Text)
	}
	assertBackedUp(t, home, config, original)
	if text := mustReadString(t, config); !strings.HasPrefix(text, original) || !strings.Contains(text, "[otel]") {
		t.Fatal(text)
	}
	if info, _ := os.Stat(config); info.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", info.Mode())
	}
}

func TestHardLinkIsReported(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	writeFileMode(t, path, `{"theme":"x"}`, 0o600)
	other := filepath.Join(home, "linked.json")
	if err := os.Link(path, other); err != nil {
		t.Skip("hard links unsupported:", err)
	}
	res, err := Run(Request{Agent: "claude-code", Home: home, Write: true, Endpoint: endpoint()})
	if err != nil || !strings.Contains(res.Text, "had 2 hard links") {
		t.Fatal(err, res.Text)
	}
	if mustReadString(t, other) != `{"theme":"x"}` {
		t.Fatal("the other link changed")
	}
}

func TestDryRunsShowOnlyManagedKeys(t *testing.T) {
	const secret = "sk-SECRET-123"
	t.Run("claude-code", func(t *testing.T) {
		home := t.TempDir()
		writeFileMode(t, filepath.Join(home, ".claude", "settings.json"), `{"env":{"ANTHROPIC_API_KEY":"`+secret+`"},"apiKeyHelper":"`+secret+`"}`, 0o600)
		res, err := Run(Request{Agent: "claude-code", Home: home, Endpoint: endpoint()})
		if err != nil || res.Wrote || strings.Contains(res.Text, secret) || !strings.Contains(res.Text, "sdf would set:") || !strings.Contains(res.Text, `"CLAUDE_CODE_ENABLE_TELEMETRY": "1"`) || !strings.Contains(res.Text, `"SessionStart"`) {
			t.Fatal(err, res.Text)
		}
	})
	t.Run("pi", func(t *testing.T) {
		home := t.TempDir()
		writeFileMode(t, filepath.Join(home, ".pi", "settings.json"), `{"providers":{"x":{"apiKey":"`+secret+`"}}}`, 0o600)
		res, err := Run(Request{Agent: "pi", Home: home, ProjectDir: home, Endpoint: endpoint()})
		if err != nil || res.Wrote || strings.Contains(res.Text, secret) || !strings.Contains(res.Text, `"otel"`) {
			t.Fatal(err, res.Text)
		}
	})
}
