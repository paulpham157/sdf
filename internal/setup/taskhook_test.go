package setup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func runTaskShell(t *testing.T, dir string, env []string) string {
	t.Helper()
	requireSh(t)
	cmd := exec.Command("sh", "-c", taskHookCommand)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("hook exit %d stderr %q stdout %q", ee.ExitCode(), ee.Stderr, out)
		}
		t.Fatalf("hook: %v stdout %q", err, out)
	}
	return string(out)
}

func writeTaskJSON(t *testing.T, dir, name string) {
	t.Helper()
	tasks := filepath.Join(dir, ".sdf", "tasks")
	if err := os.MkdirAll(tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasks, name), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func taskEnvPath(dir string) string {
	return filepath.Join(dir, "claude.env")
}

func readTaskEnv(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(taskEnvPath(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	return string(b)
}

func TestTaskHookOneTask(t *testing.T) {
	proj := t.TempDir()
	cwd := t.TempDir()
	writeTaskJSON(t, proj, "add-widget.json")
	env := taskEnvPath(cwd)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, cwd, []string{
		"CLAUDE_PROJECT_DIR=" + proj,
		"CLAUDE_ENV_FILE=" + env,
	})
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
	if got := readTaskEnv(t, cwd); got != "keep\nexport SDF_TASK='add-widget'\n" {
		t.Fatalf("env %q", got)
	}

	// No CLAUDE_PROJECT_DIR: the working directory is the project.
	dir := t.TempDir()
	writeTaskJSON(t, dir, "a.b_c-1.json")
	env = taskEnvPath(dir)
	if err := os.WriteFile(env, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out = runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	if out != "" {
		t.Fatalf("cwd stdout %q", out)
	}
	if got := readTaskEnv(t, dir); got != "export SDF_TASK='a.b_c-1'\n" {
		t.Fatalf("cwd env %q", got)
	}

	long := strings.Repeat("a", 128)
	dir = t.TempDir()
	writeTaskJSON(t, dir, long+".json")
	env = taskEnvPath(dir)
	if err := os.WriteFile(env, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out = runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	if out != "" || readTaskEnv(t, dir) != "export SDF_TASK='"+long+"'\n" {
		t.Fatalf("128-char id stdout %q env %q", out, readTaskEnv(t, dir))
	}
}

func TestTaskHookZeroTasks(t *testing.T) {
	dir := t.TempDir()
	env := taskEnvPath(dir)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	if out != "" || readTaskEnv(t, dir) != "keep\n" {
		t.Fatalf("missing dir stdout %q env %q", out, readTaskEnv(t, dir))
	}

	if err := os.MkdirAll(filepath.Join(dir, ".sdf", "tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTaskJSON(t, dir, "notes.txt")
	out = runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	if out != "" || readTaskEnv(t, dir) != "keep\n" {
		t.Fatalf("no json stdout %q env %q", out, readTaskEnv(t, dir))
	}
}

func TestTaskHookSeveralTasks(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "b.json")
	writeTaskJSON(t, dir, "a.json")
	writeTaskJSON(t, dir, "m.json")
	env := taskEnvPath(dir)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	want := "sdf: SDF_TASK is unset and several tasks match: a b m; ask which one this session is working on. See skills/sdf-task/SKILL.md\n"
	if out != want {
		t.Fatalf("stdout %q", out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("want one line, got %q", out)
	}
	if got := readTaskEnv(t, dir); got != "keep\n" {
		t.Fatalf("env was written: %q", got)
	}
}

func TestTaskHookPresetPresent(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "add-widget.json")
	writeTaskJSON(t, dir, "other.json")
	env := taskEnvPath(dir)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, dir, []string{
		"SDF_TASK=add-widget",
		"CLAUDE_ENV_FILE=" + env,
	})
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
	if got := readTaskEnv(t, dir); got != "keep\n" {
		t.Fatalf("env %q", got)
	}
}

func TestTaskHookPresetDeleted(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "other.json")
	env := taskEnvPath(dir)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, dir, []string{
		"SDF_TASK=gone",
		"CLAUDE_ENV_FILE=" + env,
	})
	want := "sdf: task gone is gone; do not recreate it or guess another. See skills/sdf-task/SKILL.md\n"
	if out != want {
		t.Fatalf("stdout %q", out)
	}
	got := readTaskEnv(t, dir)
	if got != "keep\nunset SDF_TASK\n" {
		t.Fatalf("env %q", got)
	}
	if strings.Contains(got, "other") || strings.Contains(out, "export") {
		t.Fatalf("guessed another task\nout %q\nenv %q", out, got)
	}
}

func TestTaskHookHostileFileName(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "$(touch pwned).json")
	writeTaskJSON(t, dir, "foo;echo injected.json")
	writeTaskJSON(t, dir, "-n.json")
	writeTaskJSON(t, dir, strings.Repeat("b", 129)+".json")
	writeTaskJSON(t, dir, ".hidden.json")
	env := taskEnvPath(dir)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
	if got := readTaskEnv(t, dir); got != "keep\n" {
		t.Fatalf("env %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); !os.IsNotExist(err) {
		t.Fatal("hostile file name was executed")
	}

	writeTaskJSON(t, dir, "keep-me.json")
	out = runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	if out != "" {
		t.Fatalf("with one valid stdout %q", out)
	}
	got := readTaskEnv(t, dir)
	if got != "keep\nexport SDF_TASK='keep-me'\n" {
		t.Fatalf("env %q", got)
	}
	if strings.Contains(got, "touch") || strings.Contains(got, "injected") || strings.Contains(got, "-n") {
		t.Fatalf("hostile name written: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); !os.IsNotExist(err) {
		t.Fatal("hostile file name was executed")
	}
}

func TestTaskHookNewlineInFileName(t *testing.T) {
	t.Run("alone", func(t *testing.T) {
		dir := t.TempDir()
		writeTaskJSON(t, dir, "add-widget\n.json")
		env := taskEnvPath(dir)
		if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
		if out != "" {
			t.Fatalf("stdout %q", out)
		}
		got := readTaskEnv(t, dir)
		if got != "keep\n" {
			t.Fatalf("env %q", got)
		}
		if strings.Contains(got, "export SDF_TASK") {
			t.Fatalf("exported a missing id: %q", got)
		}
	})
	t.Run("beside real", func(t *testing.T) {
		dir := t.TempDir()
		writeTaskJSON(t, dir, "only.json")
		writeTaskJSON(t, dir, "only\n.json")
		env := taskEnvPath(dir)
		if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
		if strings.Contains(out, "several") {
			t.Fatalf("treated newline name as a second task: %q", out)
		}
		if out != "" {
			t.Fatalf("stdout %q", out)
		}
		got := readTaskEnv(t, dir)
		if got != "keep\nexport SDF_TASK='only'\n" {
			t.Fatalf("env %q", got)
		}
	})
}

func TestTaskHookEnvFileUnsetStillPrints(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "only.json")
	out := runTaskShell(t, dir, nil)
	if out != "" {
		t.Fatalf("one task without env file: %q", out)
	}

	writeTaskJSON(t, dir, "second.json")
	out = runTaskShell(t, dir, nil)
	if !strings.Contains(out, "several tasks match: only second") && !strings.Contains(out, "several tasks match: second only") {
		t.Fatalf("several without env file: %q", out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("want one line, got %q", out)
	}

	dir = t.TempDir()
	out = runTaskShell(t, dir, []string{"SDF_TASK=gone"})
	if !strings.Contains(out, "task gone is gone") || !strings.Contains(out, "do not recreate") || !strings.Contains(out, "guess") {
		t.Fatalf("deleted without env file: %q", out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("want one line, got %q", out)
	}
}

func TestTaskHookInvalidPreset(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "only.json")
	env := taskEnvPath(dir)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	payload := "$(touch pwned)"
	out := runTaskShell(t, dir, []string{
		"SDF_TASK=" + payload,
		"CLAUDE_ENV_FILE=" + env,
	})
	want := "sdf: SDF_TASK is not a task id; do not recreate it or guess another. See skills/sdf-task/SKILL.md\n"
	if out != want {
		t.Fatalf("stdout %q", out)
	}
	if strings.Contains(out, "touch") || strings.Contains(out, "only") {
		t.Fatalf("echoed the value or guessed: %q", out)
	}
	if got := readTaskEnv(t, dir); got != "keep\nunset SDF_TASK\n" {
		t.Fatalf("env %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); !os.IsNotExist(err) {
		t.Fatal("invalid SDF_TASK was executed")
	}
}

func TestTaskHookEnvFileMustBeRegular(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		dir := t.TempDir()
		writeTaskJSON(t, dir, "add-widget.json")
		env := taskEnvPath(dir)
		out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
		if out != "" {
			t.Fatalf("stdout %q", out)
		}
		if _, err := os.Stat(env); !os.IsNotExist(err) {
			t.Fatalf("hook created env file: %v", err)
		}

		dir = t.TempDir()
		env = taskEnvPath(dir)
		out = runTaskShell(t, dir, []string{"SDF_TASK=gone", "CLAUDE_ENV_FILE=" + env})
		if !strings.Contains(out, "task gone is gone") {
			t.Fatalf("stdout %q", out)
		}
		if _, err := os.Stat(env); !os.IsNotExist(err) {
			t.Fatalf("unset created env file: %v", err)
		}
	})
	t.Run("fifo", func(t *testing.T) {
		dir := t.TempDir()
		writeTaskJSON(t, dir, "add-widget.json")
		env := filepath.Join(dir, "envfifo")
		if err := syscall.Mkfifo(env, 0o644); err != nil {
			t.Skip("mkfifo unavailable")
		}
		out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
		if out != "" {
			t.Fatalf("stdout %q", out)
		}
	})
}

func TestTaskHookFailOpenWhenEnvFileIsADirectory(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "add-widget.json")
	env := filepath.Join(dir, "envdir")
	if err := os.Mkdir(env, 0o755); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, dir, []string{"CLAUDE_ENV_FILE=" + env})
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
}

func TestTaskHookGrokGuard(t *testing.T) {
	dir := t.TempDir()
	writeTaskJSON(t, dir, "add-widget.json")
	env := taskEnvPath(dir)
	if err := os.WriteFile(env, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTaskShell(t, dir, []string{
		"GROK_HOOK_EVENT=session_start",
		"CLAUDE_ENV_FILE=" + env,
	})
	if out != "" || readTaskEnv(t, dir) != "keep\n" {
		t.Fatalf("grok ran the hook stdout %q env %q", out, readTaskEnv(t, dir))
	}
}

func TestTaskHookRecognizerAndClaudeInstall(t *testing.T) {
	hook := map[string]any{"type": "command", "command": taskHookCommand}
	if !isSdfTaskHook(hook) {
		t.Fatal("installed task hook is not recognized")
	}
	if isSdfDecisionBriefHook(hook) {
		t.Fatal("task hook recognized as the decision brief")
	}
	if isSdfSessionHook(hook, "claude-code") {
		t.Fatal("task hook recognized as a session-edge hook")
	}
	if isSdfTaskHook(map[string]any{"type": "command", "command": decisionBriefCommand}) {
		t.Fatal("brief command recognized as the task hook")
	}
	if isSdfTaskHook(map[string]any{"type": "command", "command": taskEnvCommand + "; echo mine"}) {
		t.Fatal("a wrapped task command was recognized")
	}
	if isSdfTaskHook(map[string]any{"type": "prompt", "command": taskEnvCommand}) {
		t.Fatal("a non-command hook was recognized")
	}
	if !isSdfTaskHook(map[string]any{"type": "command", "command": claudeGuard + taskEnvCommandV1}) {
		t.Fatal("previous task command is not recognized")
	}
	if strings.Contains(decisionBriefCommand, "SDF_TASK") || strings.Contains(agyDecisionBriefCommand, "SDF_TASK") {
		t.Fatal("codex or agy brief command mentions SDF_TASK")
	}
	if !strings.HasPrefix(taskHookCommand, claudeGuard) || !strings.Contains(taskHookCommand, "SDF_TASK") {
		t.Fatal("claude task hook lost the guard or SDF_TASK")
	}

	home := t.TempDir()
	res := claudeInit(t, home, 4318)
	if !strings.Contains(res.Text, "SDF_TASK") || !strings.Contains(res.Text, "skills/sdf-task/SKILL.md") {
		t.Fatalf("claude init note missing:\n%s", res.Text)
	}
	path := filepath.Join(home, ".claude", "settings.json")
	if !hasSessionStartCommand(t, path, taskHookCommand) {
		t.Fatal("claude settings missing the task hook")
	}
	codexHome := filepath.Join(home, "codex")
	if _, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}}); err != nil {
		t.Fatal(err)
	}
	codexBody, err := os.ReadFile(filepath.Join(codexHome, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(codexBody), "SDF_TASK") {
		t.Fatal("codex hooks.json contains SDF_TASK")
	}

	// A second copy is removed; the command is not duplicated.
	body := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":` + jsonQuote(taskHookCommand) + `},{"type":"command","command":` + jsonQuote(taskHookCommand) + `}]}]}}`
	writeSettings(t, path, body)
	if res := claudeInit(t, home, 4318); !res.Wrote {
		t.Fatal(res.Text)
	}
	n := 0
	for _, line := range eventCommands(t, path, "SessionStart") {
		if strings.HasSuffix(line, "|sdf-task") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("task hooks after dedupe: %d\n%v", n, eventCommands(t, path, "SessionStart"))
	}
}

func jsonQuote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestTaskSkillNoteOnEveryAgent(t *testing.T) {
	for _, agent := range []string{"claude-code", "codex", "opencode", "pi", "qwen", "grok", "gemini", "copilot", "agy"} {
		t.Run(agent, func(t *testing.T) {
			home := t.TempDir()
			res, err := Run(Request{
				Agent:      agent,
				Home:       home,
				CodexHome:  filepath.Join(home, "codex"),
				GrokHome:   filepath.Join(home, "grok"),
				ProjectDir: filepath.Join(home, "proj"),
				Endpoint:   Endpoint{Host: "127.0.0.1", HTTPPort: 4318, GRPCPort: 4317},
			})
			if err != nil {
				t.Fatal(err, res.Text)
			}
			for _, want := range []string{
				"SDF_TASK",
				"skills/sdf-task/SKILL.md",
				"Claude Code's SessionStart hook sets it",
				"export SDF_TASK=<id>",
				"cp -R skills/sdf-task",
			} {
				if !strings.Contains(res.Text, want) {
					t.Fatalf("missing %q\n%s", want, res.Text)
				}
			}
		})
	}
}
