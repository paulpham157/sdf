package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRollbackGrokRemovesCreatedFilesAndRestoresAnOverwrite(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	config := filepath.Join(grokHome, "config.toml")
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	original := "model = \"keep\"\n"
	writeFileMode(t, config, original, 0o640)
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}

	res, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: endpoint()})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	if !strings.Contains(res.Text, "restored "+config) || !strings.Contains(res.Text, "removed "+hook) {
		t.Fatal(res.Text)
	}
	if got := mustReadString(t, config); got != original {
		t.Fatalf("config: %q", got)
	}
	if info, err := os.Stat(config); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v %v", info, err)
	}
	if _, err := os.Stat(config + ".sdf-bak"); !os.IsNotExist(err) {
		t.Fatal("the backup of this write is still there")
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatal("created hook still exists")
	}
}

func TestRollbackRefusesEveryFileWhenOneCannotBeIdentified(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	config := filepath.Join(grokHome, "config.toml")
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	writeFileMode(t, config, "model = \"keep\"\n", 0o600)
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configBefore := mustReadString(t, config)
	bakBefore := mustReadString(t, config+".sdf-bak")

	res, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: endpoint()})
	if err == nil || !strings.Contains(err.Error(), hook) {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != configBefore {
		t.Fatal("config changed on a refused rollback")
	}
	if got := mustReadString(t, config+".sdf-bak"); got != bakBefore {
		t.Fatal("backup removed on a refused rollback")
	}
	if got := mustReadString(t, hook); got != "{}\n" {
		t.Fatal("edited hook changed")
	}
}

func TestRollbackLeavesATableBesideAnOlderBackup(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	config := filepath.Join(grokHome, "config.toml")
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	held := "[telemetry]\notel_enabled = false\n"
	writeFileMode(t, config, held, 0o600)
	older := config + ".sdf-bak.20060102T150405Z"
	if err := os.WriteFile(older, []byte("model = \"older\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	res, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: endpoint()})
	if err != nil || !strings.Contains(res.Text, "removed "+hook) || strings.Contains(res.Text, config) {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != held {
		t.Fatalf("untouched table changed: %q", got)
	}
	if got := mustReadString(t, older); got != "model = \"older\"\n" {
		t.Fatalf("older backup: %q", got)
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatal("hook still exists")
	}
}

func TestRollbackLeavesATableInitDidNotWrite(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	config := filepath.Join(grokHome, "config.toml")
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	held := "[telemetry]\notel_enabled = false\n"
	writeFileMode(t, config, held, 0o600)
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	res, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: endpoint()})
	if err != nil || !strings.Contains(res.Text, "removed "+hook) || strings.Contains(res.Text, config) {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != held {
		t.Fatalf("untouched table changed: %q", got)
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatal("hook still exists")
	}
}

func TestRollbackRefusesWhenATimestampedBackupExists(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	config := filepath.Join(grokHome, "config.toml")
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	writeFileMode(t, config, "model = \"keep\"\n", 0o600)
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config+".sdf-bak.20060102T150405Z", []byte("model = \"older\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configBefore := mustReadString(t, config)
	hookBefore := mustReadString(t, hook)
	res, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: endpoint()})
	if err == nil || !strings.Contains(err.Error(), config) || !strings.Contains(err.Error(), "more than one") {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != configBefore {
		t.Fatal("config changed")
	}
	if got := mustReadString(t, hook); got != hookBefore {
		t.Fatal("hook changed while another file blocked rollback")
	}
}

func TestRollbackNamesEveryFileThatBlocks(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	config := filepath.Join(grokHome, "config.toml")
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	writeFileMode(t, config, "model = \"keep\"\n", 0o600)
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config+".sdf-bak.20060102T150405Z", []byte("model = \"older\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configBefore := mustReadString(t, config)
	_, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: endpoint()})
	if err == nil || !strings.Contains(err.Error(), config) || !strings.Contains(err.Error(), hook) {
		t.Fatal(err)
	}
	if got := mustReadString(t, config); got != configBefore {
		t.Fatal("config changed")
	}
	if got := mustReadString(t, hook); got != "{}\n" {
		t.Fatal("hook changed")
	}
}

func TestRollbackCodexRestoresTheWholeHooksFile(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, "codex")
	config := filepath.Join(codexHome, "config.toml")
	hooks := filepath.Join(codexHome, "hooks.json")
	originalConfig := "model = \"keep\"\n"
	originalHooks := `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "echo mine"}]}
    ]
  }
}
`
	writeFileMode(t, config, originalConfig, 0o600)
	writeFileMode(t, hooks, originalHooks, 0o600)
	req := Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mustReadString(t, hooks), "echo mine") || !strings.Contains(mustReadString(t, hooks), "sdf hook stop") {
		t.Fatal(mustReadString(t, hooks))
	}
	res, err := Rollback(Request{Agent: "codex", Home: home, CodexHome: codexHome, Endpoint: endpoint()})
	if err != nil {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != originalConfig {
		t.Fatalf("config: %q", got)
	}
	if got := mustReadString(t, hooks); got != originalHooks {
		t.Fatalf("hooks:\n%s", got)
	}
}

func TestRollbackPiGlobalUsesTheGlobalPaths(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "proj")
	settings := filepath.Join(home, ".pi", "agent", "settings.json")
	ext := filepath.Join(home, ".pi", "agent", "extensions", "sdf-session.js")
	projectSettings := filepath.Join(project, ".pi", "settings.json")
	original := "{\"theme\":\"keep\"}\n"
	writeFileMode(t, settings, original, 0o644)
	req := Request{Agent: "pi", Home: home, ProjectDir: project, Global: true, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(projectSettings); !os.IsNotExist(err) {
		t.Fatal("project settings were written")
	}
	res, err := Rollback(Request{Agent: "pi", Home: home, ProjectDir: project, Global: true, Endpoint: endpoint()})
	if err != nil {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, settings); got != original {
		t.Fatalf("settings: %q", got)
	}
	if _, err := os.Stat(ext); !os.IsNotExist(err) {
		t.Fatal("extension still exists")
	}
}

func TestRollbackQwenRestoresThePreWriteFile(t *testing.T) {
	clearQwenEnv(t)
	home := t.TempDir()
	path := filepath.Join(home, ".qwen", "settings.json")
	original := "{\"theme\":\"keep\"}\n"
	writeFileMode(t, path, original, 0o600)
	if _, err := Run(qwenRequest(home, true)); err != nil {
		t.Fatal(err)
	}
	res, err := Rollback(qwenRequest(home, false))
	if err != nil {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, path); got != original {
		t.Fatalf("settings: %q", got)
	}
	if _, err := os.Stat(path + ".sdf-bak"); !os.IsNotExist(err) {
		t.Fatal("backup still exists")
	}
}

func TestRollbackNothingWhenTheAgentWasNotWritten(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	res, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: filepath.Join(home, "grok"), Endpoint: endpoint()})
	if err != nil || res.Wrote || !strings.Contains(res.Text, "nothing to roll back") {
		t.Fatal(err, res.Wrote, res.Text)
	}
}
