package setup

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/skills"
)

func TestInitWriteCopiesDecisionSkill(t *testing.T) {
	clearGrokEnv(t)
	t.Setenv("QWEN_HOME", "")
	t.Setenv("CODEX_HOME", "")

	cases := []struct {
		name  string
		agent string
		dest  func(home string) string
		prep  func(t *testing.T, home string)
	}{
		{
			name:  "claude",
			agent: "claude-code",
			dest:  func(home string) string { return filepath.Join(home, ".claude", "skills", decisionSkill) },
		},
		{
			name:  "codex",
			agent: "codex",
			dest:  func(home string) string { return filepath.Join(home, ".agents", "skills", decisionSkill) },
		},
		{
			name:  "qwen",
			agent: "qwen",
			dest:  func(home string) string { return filepath.Join(home, ".qwen", "skills", decisionSkill) },
		},
		{
			name:  "qwen-code",
			agent: "qwen-code",
			dest:  func(home string) string { return filepath.Join(home, ".qwen", "skills", decisionSkill) },
		},
		{
			name:  "pi",
			agent: "pi",
			dest:  func(home string) string { return filepath.Join(home, ".pi", "agent", "skills", decisionSkill) },
		},
		{
			name:  "grok",
			agent: "grok",
			dest:  func(home string) string { return filepath.Join(home, ".grok", "skills", decisionSkill) },
		},
		{
			name:  "grok-home",
			agent: "grok",
			dest: func(home string) string {
				return filepath.Join(home, "custom-grok", "skills", decisionSkill)
			},
			prep: func(t *testing.T, home string) {
				t.Setenv("GROK_HOME", filepath.Join(home, "custom-grok"))
			},
		},
		{
			name:  "qwen-home",
			agent: "qwen",
			dest: func(home string) string {
				return filepath.Join(home, "custom-qwen", "skills", decisionSkill)
			},
			prep: func(t *testing.T, home string) {
				t.Setenv("QWEN_HOME", filepath.Join(home, "custom-qwen"))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearGrokEnv(t)
			t.Setenv("QWEN_HOME", "")
			home := t.TempDir()
			if tc.prep != nil {
				tc.prep(t, home)
			}
			dest := tc.dest(home)
			res, err := Run(Request{
				Agent:      tc.agent,
				Home:       home,
				ProjectDir: home,
				Write:      true,
				Endpoint:   Endpoint{Host: "127.0.0.1", HTTPPort: 4318},
			})
			if err != nil {
				t.Fatal(err, res.Text)
			}
			if !strings.Contains(res.Text, "wrote "+dest+"\n") {
				t.Fatalf("missing wrote line for %s in\n%s", dest, res.Text)
			}
			assertSkillCopy(t, dest)
			if tc.name == "qwen-home" {
				if _, err := os.Stat(filepath.Join(home, ".qwen", "skills")); !os.IsNotExist(err) {
					t.Fatal("skill copied under ~/.qwen while QWEN_HOME is set", err)
				}
			}
		})
	}
}

func TestInitPrintDoesNotCreateSkillDir(t *testing.T) {
	clearGrokEnv(t)
	t.Setenv("QWEN_HOME", "")
	home := t.TempDir()
	for _, agent := range SupportedAgents {
		res, err := Run(Request{
			Agent:      agent,
			Home:       home,
			ProjectDir: home,
			Endpoint:   Endpoint{Host: "127.0.0.1", HTTPPort: 4318},
		})
		if err != nil || res.Wrote {
			t.Fatal(agent, err, res.Wrote, res.Text)
		}
		dest := skillDir(Request{Agent: agent, Home: home, GrokHome: filepath.Join(home, ".grok")})
		if !strings.Contains(res.Text, "not written (pass --write to copy "+decisionSkill+" to "+filepath.Join(dest, decisionSkill)+")") {
			t.Fatalf("%s print missing skill line:\n%s", agent, res.Text)
		}
	}
	for _, name := range []string{".claude", ".agents", ".qwen", ".pi", ".grok"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatalf("print created %s: %v", name, err)
		}
	}
}

func TestInitWriteKeepsExistingSkillDir(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	dest := filepath.Join(home, ".grok", "skills", decisionSkill)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dest, "mine.txt")
	if err := os.WriteFile(marker, []byte("keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Request{
		Agent:      "grok",
		Home:       home,
		ProjectDir: home,
		Write:      true,
		Endpoint:   Endpoint{Host: "127.0.0.1", HTTPPort: 4318},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "kept "+dest+"\n") {
		t.Fatalf("missing kept line:\n%s", res.Text)
	}
	if _, err := os.Stat(filepath.Join(dest, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("existing skill directory was merged", err)
	}
	body, err := os.ReadFile(marker)
	if err != nil || string(body) != "keep me\n" {
		t.Fatalf("marker %q %v", body, err)
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries %v %v", entries, err)
	}
}

func TestInitWriteKeepsSkillFile(t *testing.T) {
	clearGrokEnv(t)
	home := t.TempDir()
	dest := filepath.Join(home, ".claude", "skills", decisionSkill)
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Request{
		Agent:      "claude-code",
		Home:       home,
		ProjectDir: home,
		Write:      true,
		Endpoint:   Endpoint{Host: "127.0.0.1", HTTPPort: 4318},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "kept "+dest+"\n") {
		t.Fatalf("missing kept line:\n%s", res.Text)
	}
	body, readErr := os.ReadFile(dest)
	if readErr != nil || string(body) != "not a directory\n" {
		t.Fatalf("file changed: %q %v", body, readErr)
	}
}

func TestCodexSkillIgnoresCodexHome(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, "codex-home")
	t.Setenv("CODEX_HOME", codexHome)
	res, err := Run(Request{
		Agent:      "codex",
		Home:       home,
		ProjectDir: home,
		Write:      true,
		Endpoint:   Endpoint{Host: "127.0.0.1", HTTPPort: 4318},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".agents", "skills", decisionSkill)
	if !strings.Contains(res.Text, "wrote "+want+"\n") {
		t.Fatal(res.Text)
	}
	if _, err := os.Stat(filepath.Join(codexHome, "skills")); !os.IsNotExist(err) {
		t.Fatal("skill copied under CODEX_HOME", err)
	}
	assertSkillCopy(t, want)
}

func assertSkillCopy(t *testing.T, dest string) {
	t.Helper()
	for _, name := range []string{"SKILL.md", filepath.Join("scripts", "brief"), filepath.Join("scripts", "check")} {
		path := filepath.Join(dest, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(path, err)
		}
		if name != "SKILL.md" && info.Mode()&0o111 == 0 {
			t.Fatalf("%s is not executable: %v", path, info.Mode())
		}
	}
	sub, err := fs.Sub(skills.Decisions, decisionSkill)
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(path)))
		if err != nil {
			return err
		}
		want, err := fs.ReadFile(sub, path)
		if err != nil {
			return err
		}
		if string(got) != string(want) {
			t.Fatalf("%s differs from the embedded file", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
