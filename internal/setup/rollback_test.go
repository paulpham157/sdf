package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/backup"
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

func TestRollbackGrokRemovesTheDirectoriesTheWriteCreated(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, ".grok")
	original := "model = \"keep\"\n"
	writeFileMode(t, filepath.Join(grokHome, "config.toml"), original, 0o600)
	if _, err := Run(homeReq("grok", home, true)); err != nil {
		t.Fatal(err)
	}
	for _, made := range []string{filepath.Join(grokHome, "hooks", "sdf-session.json"), filepath.Join(grokHome, "skills", decisionSkill)} {
		if _, err := os.Stat(made); err != nil {
			t.Fatal(err)
		}
	}
	if res, err := Rollback(homeReq("grok", home, false)); err != nil {
		t.Fatal(err, res.Text)
	}
	entries, err := os.ReadDir(grokHome)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" {
		t.Fatalf("%s holds %v", grokHome, entries)
	}
	if got := mustReadString(t, filepath.Join(grokHome, "config.toml")); got != original {
		t.Fatalf("config: %q", got)
	}
}

func TestRollbackStepsBackThroughEachWrite(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	original := "{\"theme\":\"keep\"}\n"
	writeFileMode(t, path, original, 0o600)
	if _, err := Run(homeReq("claude-code", home, true)); err != nil {
		t.Fatal(err)
	}
	first := mustReadString(t, path)
	moved := homeReq("claude-code", home, true)
	moved.Endpoint = Endpoint{Host: "127.0.0.1", HTTPPort: 5318, GRPCPort: 5317}
	if res, err := Run(moved); err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	if mustReadString(t, path) == first {
		t.Fatal("the second write did not change settings.json")
	}
	for _, want := range []string{first, original} {
		if res, err := Rollback(homeReq("claude-code", home, false)); err != nil {
			t.Fatal(err, res.Text)
		}
		if got := mustReadString(t, path); got != want {
			t.Fatalf("settings.json %q, want %q", got, want)
		}
	}
}

func TestRollbackRefusesEveryFileWhenOneCannotBeIdentified(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	config := filepath.Join(grokHome, "config.toml")
	hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
	original := "model = \"keep\"\n"
	writeFileMode(t, config, original, 0o600)
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()}
	if _, err := Run(req); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configBefore := mustReadString(t, config)

	res, err := Rollback(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: endpoint()})
	if err == nil || !strings.Contains(err.Error(), hook) {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != configBefore {
		t.Fatal("config changed on a refused rollback")
	}
	if set, _ := setFile(t, home, config); set.State != backup.StateComplete {
		t.Fatalf("backup set %s is %s after a refused rollback", set.ID, set.State)
	}
	assertBackedUp(t, home, config, original)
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
	held := "[telemetry]\notel_enabled = false\notel_log_user_prompts = true\notel_log_assistant_responses = true\notel_log_tool_details = true\notel_log_tool_content = true\n"
	writeFileMode(t, config, held, 0o600)
	older := config + ".sdf-bak.20060102T150405Z"
	if err := os.WriteFile(older, []byte("model = \"older\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyWrite(t, Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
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
	held := "[telemetry]\notel_enabled = false\notel_log_user_prompts = true\notel_log_assistant_responses = true\notel_log_tool_details = true\notel_log_tool_content = true\n"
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
	legacyWrite(t, Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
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
	legacyWrite(t, Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: endpoint()})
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

func TestRollbackPiTakesTheSetOfThisProject(t *testing.T) {
	home := t.TempDir()
	projA, projB := filepath.Join(home, "projA"), filepath.Join(home, "projB")
	settingsA := filepath.Join(projA, ".pi", "settings.json")
	global := filepath.Join(home, ".pi", "agent", "settings.json")
	for _, req := range []Request{
		{Agent: "pi", Home: home, ProjectDir: projA, Write: true, Endpoint: endpoint()},
		{Agent: "pi", Home: home, ProjectDir: projA, Global: true, Write: true, Endpoint: endpoint()},
	} {
		if _, err := Run(req); err != nil {
			t.Fatal(err)
		}
	}

	res, err := Rollback(Request{Agent: "pi", Home: home, ProjectDir: projB, Endpoint: endpoint()})
	if err != nil || res.Text != "nothing to roll back\n" {
		t.Fatalf("rollback in a project with no write: %q, %v", res.Text, err)
	}
	for _, path := range []string{settingsA, global} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("a rollback in another project changed %s: %v", path, err)
		}
	}

	if _, err := Rollback(Request{Agent: "pi", Home: home, ProjectDir: projA, Endpoint: endpoint()}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settingsA); !os.IsNotExist(err) {
		t.Fatalf("the project settings are still there: %v", err)
	}
	if _, err := os.Stat(global); err != nil {
		t.Fatalf("the project rollback took the newer --global set: %v", err)
	}

	if _, err := Rollback(Request{Agent: "pi", Home: home, ProjectDir: projA, Global: true, Endpoint: endpoint()}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(global); !os.IsNotExist(err) {
		t.Fatalf("the global settings are still there: %v", err)
	}
}

func TestRollbackTakesANewerWriteThatOnlyCopiedTheSkill(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	config := filepath.Join(home, ".grok", "config.toml")
	skill := filepath.Join(home, ".grok", "skills", decisionSkill)
	original := "model = \"keep\"\n"
	writeFileMode(t, config, original, 0o600)
	if _, err := Run(homeReq("grok", home, true)); err != nil {
		t.Fatal(err)
	}
	written := mustReadString(t, config)
	if err := os.RemoveAll(skill); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(homeReq("grok", home, true)); err != nil {
		t.Fatal(err)
	}

	if res, err := Rollback(homeReq("grok", home, false)); err != nil {
		t.Fatal(err, res.Text)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatalf("the skill copy of the newest write is still there: %v", err)
	}
	if got := mustReadString(t, config); got != written {
		t.Fatalf("the rollback took the older write: config %q", got)
	}

	if res, err := Rollback(homeReq("grok", home, false)); err != nil {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != original {
		t.Fatalf("config %q, want %q", got, original)
	}
}

func TestRollbackTakesASkillOnlyWriteBeforeTheLegacySdfBak(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	config := filepath.Join(home, ".grok", "config.toml")
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")
	skill := filepath.Join(home, ".grok", "skills", decisionSkill)
	original := "model = \"keep\"\n"
	writeFileMode(t, config, original, 0o600)
	legacyWrite(t, homeReq("grok", home, true))
	if err := os.RemoveAll(skill); err != nil {
		t.Fatal(err)
	}
	written := mustReadString(t, config)
	if _, err := Run(homeReq("grok", home, true)); err != nil {
		t.Fatal(err)
	}

	if res, err := Rollback(homeReq("grok", home, false)); err != nil {
		t.Fatal(err, res.Text)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatalf("the skill copy of the newest write is still there: %v", err)
	}
	if got := mustReadString(t, config); got != written {
		t.Fatalf("the rollback applied the older .sdf-bak: config %q", got)
	}
	if got := mustReadString(t, config+".sdf-bak"); got != original {
		t.Fatalf(".sdf-bak: %q", got)
	}
	if _, err := os.Stat(hook); err != nil {
		t.Fatal(err)
	}

	res, err := Rollback(homeReq("grok", home, false))
	if err != nil || !strings.Contains(res.Text, "restored "+config+" from "+config+".sdf-bak") {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != original {
		t.Fatalf("config %q, want %q", got, original)
	}
}

func TestRollbackPiTakesASkillOnlyWriteOnlyInItsProject(t *testing.T) {
	home := t.TempDir()
	projA, projB := filepath.Join(home, "projA"), filepath.Join(home, "projB")
	settingsA := filepath.Join(projA, ".pi", "settings.json")
	skill := filepath.Join(home, ".pi", "agent", "skills", decisionSkill)
	writeA := Request{Agent: "pi", Home: home, ProjectDir: projA, Write: true, Endpoint: endpoint()}
	if _, err := Run(writeA); err != nil {
		t.Fatal(err)
	}
	settings := mustReadString(t, settingsA)
	if err := os.RemoveAll(skill); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(writeA); err != nil {
		t.Fatal(err)
	}

	res, err := Rollback(Request{Agent: "pi", Home: home, ProjectDir: projB, Endpoint: endpoint()})
	if err != nil || res.Text != "nothing to roll back\n" {
		t.Fatalf("rollback in a project with no write: %q, %v", res.Text, err)
	}
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("a rollback in another project took the skill copy: %v", err)
	}

	if res, err := Rollback(Request{Agent: "pi", Home: home, ProjectDir: projA, Endpoint: endpoint()}); err != nil {
		t.Fatal(err, res.Text)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatalf("the skill copy of the newest write is still there: %v", err)
	}
	if got := mustReadString(t, settingsA); got != settings {
		t.Fatalf("the rollback took the older write: settings %q", got)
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

// A stow-style link points at another directory. Init writes through it.
// Rollback has to remove or restore the target and leave the link alone.
func TestRollbackKeepsAStowSymlink(t *testing.T) {
	for _, agent := range []string{"grok", "codex", "pi", "claude-code"} {
		t.Run(agent, func(t *testing.T) {
			if agent == "grok" {
				clearGrokEnv(t)
			}
			t.Run("created target", func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				req, files := agentStow(agent, home, false)
				plantStow(t, files)
				if res, err := Run(req); err != nil || !res.Wrote {
					t.Fatal(err, res.Text)
				}
				for _, f := range files {
					assertSymlink(t, f.link, f.rel)
					if _, err := os.Stat(f.target); err != nil {
						t.Fatalf("init did not create %s through the link: %v", f.target, err)
					}
				}
				req.Write = false
				res, err := Rollback(req)
				if err != nil {
					t.Fatal(err, res.Text)
				}
				for _, f := range files {
					info, lerr := os.Lstat(f.link)
					linkOK := lerr == nil && info.Mode()&os.ModeSymlink != 0
					got := ""
					if linkOK {
						got, _ = os.Readlink(f.link)
					}
					_, terr := os.Lstat(f.target)
					if !linkOK || got != f.rel || !os.IsNotExist(terr) || !strings.Contains(res.Text, "removed") {
						t.Fatalf("%s: symlink ok=%v readlink=%q want %q; target %s gone=%v (%v); text:\n%s",
							f.link, linkOK, got, f.rel, f.target, os.IsNotExist(terr), terr, res.Text)
					}
				}
				assertNoSdfLeftovers(t, home)
			})
			t.Run("preexisting target", func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				req, files := agentStow(agent, home, true)
				plantStow(t, files)
				if res, err := Run(req); err != nil || !res.Wrote {
					t.Fatal(err, res.Text)
				}
				for _, f := range files {
					assertSymlink(t, f.link, f.rel)
					assertBackedUp(t, home, f.link, f.body)
					if got := mustReadString(t, f.target); got == f.body {
						t.Fatalf("init did not overwrite %s", f.target)
					}
				}
				req.Write = false
				res, err := Rollback(req)
				if err != nil {
					t.Fatal(err, res.Text)
				}
				for _, f := range files {
					assertSymlink(t, f.link, f.rel)
					if got := mustReadString(t, f.target); got != f.body {
						t.Fatalf("%s restored %q, want %q\n%s", f.target, got, f.body, res.Text)
					}
					if _, err := os.Lstat(f.link + ".sdf-bak"); !os.IsNotExist(err) {
						t.Fatalf("backup beside %s still there: %v", f.link, err)
					}
				}
				assertNoSdfLeftovers(t, home)
			})
		})
	}
}

// A file that merely matches what init would write is not proof init created
// it. With no .sdf-bak, rollback has to refuse and leave every byte alone.
func TestRollbackRefusesAMatchingFileWithNoProof(t *testing.T) {
	url := endpoint().base() + "/v1/sessions"

	t.Run("codex hooks.json", func(t *testing.T) {
		home := t.TempDir()
		codexHome := filepath.Join(home, ".codex")
		config := filepath.Join(codexHome, "config.toml")
		hooks := filepath.Join(codexHome, "hooks.json")
		// An [otel] table whose prompt gate is already on, so init leaves the config alone.
		configBody := "model = \"keep\"\n\n[otel]\nenvironment = \"mine\"\nlog_user_prompt = true\n"
		hooksBody := codexHooks(url)
		writeFileMode(t, config, configBody, 0o600)
		writeFileMode(t, hooks, hooksBody, 0o600)
		res := legacyWrite(t, homeReq("codex", home, true))
		if res.Wrote || !strings.Contains(res.Text, "already has these values") {
			t.Fatal(res.Wrote, res.Text)
		}
		if backups, _ := filepath.Glob(hooks + ".sdf-bak*"); len(backups) != 0 {
			t.Fatal(backups)
		}
		if got := mustReadString(t, hooks); got != hooksBody {
			t.Fatal("init rewrote hooks.json")
		}
		assertRollbackRefuses(t, homeReq("codex", home, false), hooks, config)
		if got := mustReadString(t, config); got != configBody {
			t.Fatalf("config changed: %q", got)
		}
	})

	t.Run("grok hook", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		grokHome := filepath.Join(home, ".grok")
		config := filepath.Join(grokHome, "config.toml")
		hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
		configBody := "model = \"keep\"\n\n[telemetry]\notel_enabled = false\notel_log_user_prompts = true\notel_log_assistant_responses = true\notel_log_tool_details = true\notel_log_tool_content = true\n"
		hookBody := grokHooks(url)
		writeFileMode(t, config, configBody, 0o600)
		writeFileMode(t, hook, hookBody, 0o600)
		res := legacyWrite(t, homeReq("grok", home, true))
		if res.Wrote || !strings.Contains(res.Text, "already has these values") {
			t.Fatal(res.Wrote, res.Text)
		}
		if backups, _ := filepath.Glob(hook + ".sdf-bak*"); len(backups) != 0 {
			t.Fatal(backups)
		}
		assertRollbackRefuses(t, homeReq("grok", home, false), hook, config)
	})

	t.Run("pi extension", func(t *testing.T) {
		home := t.TempDir()
		settings := filepath.Join(home, ".pi", "settings.json")
		ext := filepath.Join(home, ".pi", "extensions", "sdf-session.js")
		settingsBody := piSettingsInitLeaves(t)
		extBody := piExtension(url)
		writeFileMode(t, settings, settingsBody, 0o644)
		writeFileMode(t, ext, extBody, 0o600)
		res := legacyWrite(t, homeReq("pi", home, true))
		if res.Wrote {
			t.Fatal(res.Wrote, res.Text)
		}
		if got := mustReadString(t, ext); got != extBody {
			t.Fatal("init rewrote the extension")
		}
		if got := mustReadString(t, settings); got != settingsBody {
			t.Fatal("init rewrote settings")
		}
		if backups, _ := filepath.Glob(ext + ".sdf-bak*"); len(backups) != 0 {
			t.Fatal(backups)
		}
		assertRollbackRefuses(t, homeReq("pi", home, false), ext, settings)
	})

	t.Run("grok config block", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		grokHome := filepath.Join(home, ".grok")
		config := filepath.Join(grokHome, "config.toml")
		hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
		block := grokBlock(endpoint(), true)
		writeFileMode(t, config, block, 0o600)
		res := legacyWrite(t, homeReq("grok", home, true))
		if !strings.Contains(res.Text, "already has these values") {
			t.Fatal(res.Text)
		}
		if got := mustReadString(t, config); got != block {
			t.Fatal("init rewrote the hand-written block")
		}
		if _, err := os.Stat(config + ".sdf-bak"); !os.IsNotExist(err) {
			t.Fatal("hand-written config got a backup", err)
		}
		if _, err := os.Stat(hook); err != nil {
			t.Fatal("init did not create the hook", err)
		}
		assertRollbackRefuses(t, homeReq("grok", home, false), config, hook)
	})

	t.Run("claude settings", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".claude", "settings.json")
		body := claudeFresh(t)
		writeFileMode(t, path, body, 0o600)
		res := legacyWrite(t, homeReq("claude-code", home, true))
		if res.Wrote || !strings.Contains(res.Text, "already has these values") {
			t.Fatal(res.Wrote, res.Text)
		}
		if backups, _ := filepath.Glob(path + ".sdf-bak*"); len(backups) != 0 {
			t.Fatal(backups)
		}
		assertRollbackRefuses(t, homeReq("claude-code", home, false), path)
	})

	t.Run("append backup deleted", func(t *testing.T) {
		clearGrokEnv(t)
		home := t.TempDir()
		grokHome := filepath.Join(home, ".grok")
		config := filepath.Join(grokHome, "config.toml")
		hook := filepath.Join(grokHome, "hooks", "sdf-session.json")
		writeFileMode(t, config, "model = \"keep\"\n", 0o600)
		legacyWrite(t, homeReq("grok", home, true))
		bak := config + ".sdf-bak"
		if _, err := os.Stat(bak); err != nil {
			t.Fatal("init did not back up the overwrite", err)
		}
		if err := os.Remove(bak); err != nil {
			t.Fatal(err)
		}
		assertRollbackRefuses(t, homeReq("grok", home, false), config, hook)
	})
}

func TestBackupSetLegacySdfBakRollsBackAWriteNoSetRecorded(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	config := filepath.Join(home, ".grok", "config.toml")
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")
	original := "model = \"keep\"\n"
	writeFileMode(t, config, original, 0o640)
	legacyWrite(t, homeReq("grok", home, true))
	written := mustReadString(t, config)
	assertNoSets(t, home)

	res, err := Rollback(homeReq("grok", home, false))
	if err != nil || !res.Wrote || !strings.Contains(res.Text, "restored "+config+" from "+config+".sdf-bak") || !strings.Contains(res.Text, "removed "+hook) {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != original {
		t.Fatalf("config: %q", got)
	}
	if info, err := os.Stat(config); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v %v", info, err)
	}
	for _, gone := range []string{config + ".sdf-bak", hook} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s still exists: %v", gone, err)
		}
	}
	led, err := loadCreatedLedger(home)
	if err != nil || led.Created[hook] != "" {
		t.Fatal(err, led.Created)
	}

	sets := journalSets(t, home)
	if len(sets) != 1 || sets[0].Command != "init grok --rollback" {
		t.Fatalf("sets %+v", sets)
	}
	if _, err := journalOf(t, home).Rollback(sets[0].ID, backup.RollbackOptions{Command: "rollback " + string(sets[0].ID)}); err != nil {
		t.Fatal(err)
	}
	if got := mustReadString(t, config); got != written {
		t.Fatalf("config after undoing the rollback: %q", got)
	}
	if got := mustReadString(t, config+".sdf-bak"); got != original {
		t.Fatalf(".sdf-bak after undoing the rollback: %q", got)
	}
	if _, err := os.Stat(hook); err != nil {
		t.Fatal(err)
	}
}

func TestBackupSetLegacySdfBakIsLeftAloneWhenASetRecordedTheWrite(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	config := filepath.Join(home, ".grok", "config.toml")
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")
	original := "model = \"keep\"\n"
	older := "model = \"older\"\n"
	writeFileMode(t, config, original, 0o600)
	writeFileMode(t, config+".sdf-bak", older, 0o600)
	if _, err := Run(homeReq("grok", home, true)); err != nil {
		t.Fatal(err)
	}
	if backups, _ := filepath.Glob(config + ".sdf-bak*"); len(backups) != 1 {
		t.Fatal(backups)
	}
	res, err := Rollback(homeReq("grok", home, false))
	if err != nil || !strings.Contains(res.Text, "restored "+config) || !strings.Contains(res.Text, "removed "+hook) {
		t.Fatal(err, res.Text)
	}
	if got := mustReadString(t, config); got != original {
		t.Fatalf("config: %q", got)
	}
	if got := mustReadString(t, config+".sdf-bak"); got != older {
		t.Fatalf(".sdf-bak: %q", got)
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatal("hook still exists", err)
	}
}

func TestRollbackRemovesFilesACleanInitCreated(t *testing.T) {
	for _, agent := range []string{"grok", "codex", "pi", "claude-code", "qwen"} {
		t.Run(agent, func(t *testing.T) {
			switch agent {
			case "grok":
				clearGrokEnv(t)
			case "qwen":
				clearQwenEnv(t)
			}
			home := t.TempDir()
			if res, err := Run(homeReq(agent, home, true)); err != nil || !res.Wrote {
				t.Fatal(err, res.Text)
			}
			res, err := Rollback(homeReq(agent, home, false))
			if err != nil || !res.Wrote {
				t.Fatal(err, res.Text)
			}
			for _, path := range filesInitCreates(agent, home) {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("%s still exists: %v", path, err)
				}
				if !strings.Contains(res.Text, "removed "+path) {
					t.Fatal(res.Text)
				}
			}
		})
	}
}

func homeReq(agent, home string, write bool) Request {
	return Request{
		Agent: agent, Home: home, Write: write, Endpoint: endpoint(),
		GrokHome: filepath.Join(home, ".grok"), CodexHome: filepath.Join(home, ".codex"),
		ProjectDir: home,
	}
}

func filesInitCreates(agent, home string) []string {
	switch agent {
	case "grok":
		g := filepath.Join(home, ".grok")
		return []string{filepath.Join(g, "config.toml"), filepath.Join(g, "hooks", "sdf-session.json")}
	case "codex":
		c := filepath.Join(home, ".codex")
		return []string{filepath.Join(c, "config.toml"), filepath.Join(c, "hooks.json")}
	case "pi":
		return []string{
			filepath.Join(home, ".pi", "settings.json"),
			filepath.Join(home, ".pi", "extensions", "sdf-session.js"),
		}
	case "claude-code":
		return []string{filepath.Join(home, ".claude", "settings.json")}
	case "qwen":
		return []string{filepath.Join(home, ".qwen", "settings.json")}
	default:
		return nil
	}
}

type stowFile struct {
	link   string
	rel    string
	target string
	body   string
}

func agentStow(agent, home string, preexisting bool) (Request, []stowFile) {
	dot := filepath.Join(home, "dotfiles", agent)
	var files []stowFile
	add := func(link, rel, target, body string) {
		if !preexisting {
			body = ""
		}
		files = append(files, stowFile{link: link, rel: rel, target: target, body: body})
	}
	switch agent {
	case "grok":
		g := filepath.Join(home, ".grok")
		add(filepath.Join(g, "config.toml"),
			filepath.Join("..", "dotfiles", agent, "config.toml"),
			filepath.Join(dot, "config.toml"),
			"model = \"keep\"\n")
		add(filepath.Join(g, "hooks", "sdf-session.json"),
			filepath.Join("..", "..", "dotfiles", agent, "sdf-session.json"),
			filepath.Join(dot, "sdf-session.json"),
			"{}\n")
	case "codex":
		c := filepath.Join(home, ".codex")
		add(filepath.Join(c, "config.toml"),
			filepath.Join("..", "dotfiles", agent, "config.toml"),
			filepath.Join(dot, "config.toml"),
			"model = \"keep\"\n")
		add(filepath.Join(c, "hooks.json"),
			filepath.Join("..", "dotfiles", agent, "hooks.json"),
			filepath.Join(dot, "hooks.json"),
			"{}\n")
	case "pi":
		add(filepath.Join(home, ".pi", "settings.json"),
			filepath.Join("..", "dotfiles", agent, "settings.json"),
			filepath.Join(dot, "settings.json"),
			"{\"theme\":\"keep\"}\n")
		add(filepath.Join(home, ".pi", "extensions", "sdf-session.js"),
			filepath.Join("..", "..", "dotfiles", agent, "sdf-session.js"),
			filepath.Join(dot, "sdf-session.js"),
			"// old\n")
	case "claude-code":
		add(filepath.Join(home, ".claude", "settings.json"),
			filepath.Join("..", "dotfiles", agent, "settings.json"),
			filepath.Join(dot, "settings.json"),
			"{\"theme\":\"keep\"}\n")
	}
	return homeReq(agent, home, true), files
}

func plantStow(t *testing.T, files []stowFile) {
	t.Helper()
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f.target), 0o700); err != nil {
			t.Fatal(err)
		}
		if f.body != "" {
			if err := os.WriteFile(f.target, []byte(f.body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(f.link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(f.rel, f.link); err != nil {
			t.Fatal(err)
		}
	}
}

func assertSymlink(t *testing.T, link, rel string) {
	t.Helper()
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("%s is not a symlink: %v", link, err)
	}
	if got, err := os.Readlink(link); err != nil || got != rel {
		t.Fatalf("%s readlink %q, want %q (%v)", link, got, rel, err)
	}
}

func assertNoSdfLeftovers(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if strings.Contains(name, ".sdf-bak") || strings.Contains(name, ".sdf-tmp") {
			t.Errorf("stray %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertRollbackRefuses(t *testing.T, req Request, paths ...string) {
	t.Helper()
	before := make([]string, len(paths))
	for i, path := range paths {
		before[i] = mustReadString(t, path)
	}
	res, err := Rollback(req)
	if err == nil || !strings.Contains(err.Error(), paths[0]) {
		t.Fatalf("err=%v\n%s", err, res.Text)
	}
	for i, path := range paths {
		if got := mustReadString(t, path); got != before[i] {
			t.Fatalf("%s changed", path)
		}
	}
}

func claudeFresh(t *testing.T) string {
	t.Helper()
	ep := endpoint()
	env := claudeEnv(ep, true)
	body, err := mergeInitBytes(nil, func(root map[string]any) (bool, error) {
		envChanged, err := mergeStringMap(root, "env", env)
		if err != nil {
			return false, err
		}
		hooksChanged, err := mergeInitHooks(root, "claude-code", claudeHooks(ep.base()+"/v1/sessions"))
		if err != nil {
			return false, err
		}
		return envChanged || hooksChanged, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func piSettingsInitLeaves(t *testing.T) string {
	t.Helper()
	body, err := mergeInitBytes([]byte("{\"theme\":\"keep\"}\n"), func(root map[string]any) (bool, error) {
		return mergeAnyMap(root, "otel", piOtel(endpoint()))
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
