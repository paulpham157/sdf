package setup

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRollbackOfOnePiProjectKeepsTheSkillAnotherProjectUses(t *testing.T) {
	home := t.TempDir()
	p1 := filepath.Join(home, "p1")
	p2 := filepath.Join(home, "p2")
	if err := os.MkdirAll(p1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p2, 0o755); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(home, ".pi", "agent", "skills", decisionSkill)
	req := func(project string) Request {
		return Request{Agent: "pi", Home: home, ProjectDir: project, Endpoint: endpoint()}
	}
	write := func(project string) {
		t.Helper()
		r := req(project)
		r.Write = true
		if _, err := Run(r); err != nil {
			t.Fatal(err)
		}
	}
	write(p1)
	write(p2)
	if _, err := os.Stat(filepath.Join(skill, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	p2Settings := filepath.Join(p2, ".pi", "settings.json")
	p2Ext := filepath.Join(p2, ".pi", "extensions", "sdf-session.js")
	settings, ext := mustReadString(t, p2Settings), mustReadString(t, p2Ext)

	if _, err := Rollback(req(p1)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("rolling back p1 removed %s, which p2 still uses: %v", skill, err)
	}
	if got := mustReadString(t, p2Settings); got != settings {
		t.Fatalf("p2 settings = %q, want them unchanged", got)
	}
	if got := mustReadString(t, p2Ext); got != ext {
		t.Fatalf("p2 extension = %q, want it unchanged", got)
	}

	if _, err := Rollback(req(p2)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatalf("rolling back both projects left %s: %v", skill, err)
	}
	if _, err := os.Stat(p2Settings); !os.IsNotExist(err) {
		t.Fatalf("p2 settings still exist: %v", err)
	}
}

func TestRollbackOfTheLaterPiProjectFirstStillRemovesTheSkillLast(t *testing.T) {
	home := t.TempDir()
	p1 := filepath.Join(home, "p1")
	p2 := filepath.Join(home, "p2")
	if err := os.MkdirAll(p1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p2, 0o755); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(home, ".pi", "agent", "skills", decisionSkill)
	req := func(project string, write bool) Request {
		return Request{Agent: "pi", Home: home, ProjectDir: project, Write: write, Endpoint: endpoint()}
	}
	if _, err := Run(req(p1, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(req(p2, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(req(p2, false)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("rolling back p2 first removed the skill p1 created: %v", err)
	}
	if _, err := Rollback(req(p1, false)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatalf("rolling back both projects left %s: %v", skill, err)
	}
}

func TestGrokWriteRefusesALinkThroughAMissingDirectoryThenDotDot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	home := t.TempDir()
	grok := filepath.Join(home, ".grok")
	if err := os.MkdirAll(grok, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(grok, "real.toml")
	const original = "[ui]\ntheme = \"dark\"\n"
	if err := os.WriteFile(real, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(grok, "config.toml")
	if err := os.Symlink("nodir/../real.toml", link); err != nil {
		t.Fatal(err)
	}

	_, err := Run(Request{Agent: "grok", Home: home, Write: true, Endpoint: endpoint()})
	if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "nodir") {
		t.Fatalf("init grok --write = %v, want a refusal naming %s and nodir", err, link)
	}
	if got := mustReadString(t, real); got != original {
		t.Fatalf("real.toml = %q, want it untouched", got)
	}
	info, statErr := os.Lstat(link)
	if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config.toml = %v, %v, want the symlink left in place", info, statErr)
	}
}
