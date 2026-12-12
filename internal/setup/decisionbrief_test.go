package setup

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func hasSessionStartCommand(t *testing.T, path, want string) bool {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatal(err)
	}
	for _, g := range root.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			if h.Command == want {
				return true
			}
		}
	}
	return false
}

func requireSh(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not available")
	}
}

func briefHook(command string) map[string]any {
	return map[string]any{"type": "command", "command": command}
}

func sessionStartBriefTimeouts(t *testing.T, path string) []int {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string  `json:"type"`
				Command string  `json:"command"`
				Timeout float64 `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, g := range root.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			if isSdfDecisionBriefHook(map[string]any{"type": h.Type, "command": h.Command}) {
				out = append(out, int(h.Timeout))
			}
		}
	}
	return out
}

func TestClaudeAndCodexInitInstallTheDecisionBriefHook(t *testing.T) {
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude", "settings.json")
	writeSettings(t, claudePath, userSettings)
	if res := claudeInit(t, home, 4318); !res.Wrote {
		t.Fatal(res.Text)
	}
	sameList(t, "claude SessionStart", eventCommands(t, claudePath, "SessionStart"), []string{
		"startup|echo user-start-1", "|echo user-start-2", "|sdf http://127.0.0.1:4318/v1/sessions", "|sdf-brief",
	})
	sameList(t, "claude PreToolUse", eventCommands(t, claudePath, "PreToolUse"), []string{"Bash|echo pre"})
	if got := sessionStartBriefTimeouts(t, claudePath); len(got) != 1 || got[0] != decisionBriefTimeout {
		t.Fatalf("claude brief timeouts %v, want [%d]", got, decisionBriefTimeout)
	}
	if decisionBriefCommandFor("claude-code") != claudeGuard+decisionBriefCommand {
		t.Fatal("claude brief command lost the GROK_HOOK_EVENT guard")
	}
	if !hasSessionStartCommand(t, claudePath, decisionBriefCommandFor("claude-code")) {
		t.Fatal("claude brief hook is missing the GROK_HOOK_EVENT guard")
	}

	codexHome := filepath.Join(home, "codex")
	codexPath := filepath.Join(codexHome, "hooks.json")
	res, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	sameList(t, "codex SessionStart", eventCommands(t, codexPath, "SessionStart"), []string{
		"|sdf http://127.0.0.1:4318/v1/sessions", "|sdf-brief",
	})
	if got := sessionStartBriefTimeouts(t, codexPath); len(got) != 1 || got[0] != decisionBriefTimeout {
		t.Fatalf("codex brief timeouts %v, want [%d]", got, decisionBriefTimeout)
	}
	codexBody, _ := os.ReadFile(codexPath)
	if strings.Contains(string(codexBody), "GROK_HOOK_EVENT") {
		t.Fatal("codex brief hook should not have the Claude Grok guard")
	}
	if strings.Contains(string(codexBody), "PreToolUse") {
		t.Fatal("codex init should not write PreToolUse")
	}
}

func TestDecisionBriefInitRerunIsANoOp(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	claudeInit(t, home, 4318)
	before, _ := os.ReadFile(path)
	if res := claudeInit(t, home, 4318); res.Wrote {
		t.Fatal(res.Text)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("second claude init changed settings.json")
	}

	codexHome := filepath.Join(home, "codex")
	res, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	hooks := filepath.Join(codexHome, "hooks.json")
	before, _ = os.ReadFile(hooks)
	again, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || again.Wrote {
		t.Fatal(err, again.Text)
	}
	after, _ = os.ReadFile(hooks)
	if string(before) != string(after) {
		t.Fatal("second codex init changed hooks.json")
	}
}

func TestDecisionBriefUpdatesOldHookInPlaceAndDedupes(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	// An earlier unreleased form without exec or timeout, plus a duplicate,
	// sitting inside the user's matcher group.
	old := claudeGuard + decisionBriefCommandV1
	settings := map[string]any{"hooks": map[string]any{
		"SessionStart": []any{
			map[string]any{"matcher": "startup", "hooks": []any{
				map[string]any{"type": "command", "command": "echo user-start"},
				map[string]any{"type": "command", "command": old},
			}},
			map[string]any{"hooks": []any{map[string]any{"type": "command", "command": old}}},
			map[string]any{"matcher": "resume", "hooks": []any{map[string]any{"type": "command", "command": "echo resume"}}},
		},
		"PreToolUse": []any{
			map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": "echo pre"}}},
		},
	}}
	body, _ := json.MarshalIndent(settings, "", "  ")
	writeSettings(t, path, string(body))
	if res := claudeInit(t, home, 4318); !res.Wrote {
		t.Fatal(res.Text)
	}
	sameList(t, "SessionStart", eventCommands(t, path, "SessionStart"), []string{
		"startup|echo user-start", "startup|sdf-brief", "resume|echo resume", "|sdf http://127.0.0.1:4318/v1/sessions",
	})
	sameList(t, "PreToolUse", eventCommands(t, path, "PreToolUse"), []string{"Bash|echo pre"})
	if got := sessionStartBriefTimeouts(t, path); len(got) != 1 || got[0] != decisionBriefTimeout {
		t.Fatalf("brief timeouts after upgrade %v, want [%d]", got, decisionBriefTimeout)
	}
	if res := claudeInit(t, home, 4318); res.Wrote {
		t.Fatal("rerun after the brief upgrade changed the file")
	}
}

func TestDecisionBriefDoesNotTakeOverAUserBriefHook(t *testing.T) {
	user := "sdf decision brief"
	if isSdfDecisionBriefHook(briefHook(user)) {
		t.Fatal("a bare `sdf decision brief` was treated as sdf's hook")
	}
	wrapped := decisionBriefCommand + "; echo mine"
	if isSdfDecisionBriefHook(briefHook(wrapped)) {
		t.Fatal("a wrapped brief command was treated as sdf's hook")
	}
	prefixed := "echo mine; " + decisionBriefCommand
	if isSdfDecisionBriefHook(briefHook(prefixed)) {
		t.Fatal("a prefixed brief command was treated as sdf's hook")
	}

	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	writeSettings(t, path, `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "sdf decision brief"}]}]}}`)
	claudeInit(t, home, 4318)
	sameList(t, "SessionStart", eventCommands(t, path, "SessionStart"), []string{
		"|sdf decision brief", "|sdf http://127.0.0.1:4318/v1/sessions", "|sdf-brief",
	})
}

func TestDecisionBriefRecognizerMatchesWrittenFormsOnly(t *testing.T) {
	forms := sdfDecisionBriefForms(t)
	if len(forms) != 6 {
		t.Fatalf("testdata has %d forms, want 6 (current pair, then the exec and || exit 0 pairs)", len(forms))
	}
	for _, form := range forms {
		hook := briefHook(form[1])
		if !isSdfDecisionBriefHook(hook) {
			t.Errorf("%s brief hook sdf wrote is not recognized: %s", form[0], form[1])
		}
		if isSdfSessionHook(hook, form[0]) {
			t.Errorf("%s brief hook was treated as a session-edge hook", form[0])
		}
	}
	if decisionBriefCommandFor("claude-code") != forms[0][1] || decisionBriefCommandFor("codex") != forms[1][1] {
		t.Fatal("testdata does not match the current generators")
	}
	for _, url := range []string{"http://127.0.0.1:4318/v1/sessions", "http://example.test:4318/v1/sessions"} {
		for tool, command := range claudeHooks(url) {
			if isSdfDecisionBriefHook(briefHook(command)) {
				t.Errorf("claude %s edge hook recognized as a brief hook", tool)
			}
		}
		for event, command := range codexHookCommands(url) {
			if isSdfDecisionBriefHook(briefHook(command)) {
				t.Errorf("codex %s edge hook recognized as a brief hook", event)
			}
		}
	}
	if isSdfDecisionBriefHook(map[string]any{"type": "prompt", "command": decisionBriefCommand}) {
		t.Error("a non-command hook was treated as the brief hook")
	}
}

func sdfDecisionBriefForms(t *testing.T) [][2]string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "sdf_decision_brief_hooks.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	var out [][2]string
	for _, line := range strings.Split(string(body), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		tool, command, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("bad line %q", line)
		}
		out = append(out, [2]string{tool, command})
	}
	return out
}

func TestDecisionBriefCommandFailOpen(t *testing.T) {
	requireSh(t)
	dir := t.TempDir()
	sdfBin := filepath.Join(dir, "sdf")
	marker := filepath.Join(dir, "ran")

	writeFakeSdf := func(script string) {
		t.Helper()
		if err := os.WriteFile(sdfBin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	without := func(key string, env []string) []string {
		prefix := key + "="
		var out []string
		for _, item := range env {
			if !strings.HasPrefix(item, prefix) {
				out = append(out, item)
			}
		}
		return out
	}
	run := func(command string, extraEnv []string) (stdout string, err error) {
		t.Helper()
		cmd := exec.Command("sh", "-c", command)
		env := without("GROK_HOOK_EVENT", without("PATH", os.Environ()))
		env = append(env, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		cmd.Env = append(env, extraEnv...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}

	writeFakeSdf("#!/bin/sh\necho 'constraint: do not push'\n")
	out, err := run(decisionBriefCommand, nil)
	if err != nil || out != "constraint: do not push\n" {
		t.Fatalf("success: err=%v out=%q", err, out)
	}

	const unavailable = "sdf decision brief unavailable: run sdf decision list\n"
	writeFakeSdf("#!/bin/sh\necho 'sdf decision brief unavailable: run sdf decision list'\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != unavailable {
		t.Fatalf("unavailable line: err=%v out=%q", err, out)
	}

	const tsv = "constraint\tkeep-local\tuser\tDo not push.\nblocked\tship-it\tagent\tPush now.\n"
	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote(tsv) + "\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != tsv {
		t.Fatalf("tsv: err=%v out=%q want %q", err, out, tsv)
	}

	payload := strings.Repeat("A", 2047) + "\n"
	payloadPath := filepath.Join(dir, "payload")
	if err := os.WriteFile(payloadPath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFakeSdf("#!/bin/sh\ncat " + shQuote(payloadPath) + "\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != payload {
		t.Fatalf("2048-byte payload: err=%v len=%d want 2048", err, len(out))
	}

	writeFakeSdf("#!/bin/sh\necho 'usage: sdf decision brief [--db PATH]'\nexit 2\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != "" {
		t.Fatalf("usage exit 2: err=%v out=%q", err, out)
	}

	writeFakeSdf("#!/bin/sh\necho leaked\nexit 1\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != "" {
		t.Fatalf("exit 1: err=%v out=%q", err, out)
	}

	writeFakeSdf("#!/bin/sh\necho leaked\nexit 139\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != "" {
		t.Fatalf("exit 139: err=%v out=%q", err, out)
	}

	writeFakeSdf("#!/bin/sh\necho leaked\nkill -9 $$\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != "" {
		t.Fatalf("kill 137: err=%v out=%q", err, out)
	}

	writeFakeSdf("#!/bin/sh\nexit 0\n")
	out, err = run(decisionBriefCommand, nil)
	if err != nil || out != "" {
		t.Fatalf("empty: err=%v out=%q", err, out)
	}

	emptyPath := filepath.Join(dir, "empty")
	if err := os.Mkdir(emptyPath, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", decisionBriefCommand)
	cmd.Env = append(envWithout("PATH"), "PATH="+emptyPath)
	out2, err := cmd.Output()
	if err != nil || string(out2) != "" {
		t.Fatalf("missing sdf: err=%v out=%q", err, out2)
	}

	writeFakeSdf("#!/bin/sh\ntouch " + marker + "\necho leaked\n")
	_ = os.Remove(marker)
	out, err = run(claudeGuard+decisionBriefCommand, []string{"GROK_HOOK_EVENT=session_start"})
	if err != nil || out != "" {
		t.Fatalf("grok guard: err=%v out=%q", err, out)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("claude brief hook ran sdf under GROK_HOOK_EVENT")
	}
	out, err = run(claudeGuard+decisionBriefCommand, []string{"GROK_HOOK_EVENT="})
	if err != nil || out != "leaked\n" {
		t.Fatalf("claude brief without grok: err=%v out=%q", err, out)
	}
}

func TestGrokInitInstallsAPreToolUseDecisionBriefHook(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GROK_HOME", filepath.Join(home, ".grok"))
	res, err := Run(Request{Agent: "grok", Home: home, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	path := filepath.Join(home, ".grok", "hooks", "sdf-session.json")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Contains(text, decisionBriefCommand) || strings.Contains(text, "sdf-brief") {
		t.Fatalf("grok hook contains Claude's raw-stdout brief command:\n%s", text)
	}
	if !strings.Contains(text, "SessionStart") || !strings.Contains(text, "/v1/sessions") {
		t.Fatal(text)
	}
	if strings.Count(text, "SessionStart") != 1 {
		t.Fatalf("SessionStart count:\n%s", text)
	}
	var root struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout *int   `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatal(err)
	}
	groups := root.Hooks["PreToolUse"]
	if len(groups) != 1 || len(groups[0].Hooks) != 1 {
		t.Fatalf("PreToolUse groups: %+v", groups)
	}
	hook := groups[0].Hooks[0]
	if hook.Type != "command" || hook.Command != grokDecisionBriefCommand() {
		t.Fatalf("PreToolUse command:\n%s", hook.Command)
	}
	if hook.Timeout == nil || *hook.Timeout != decisionBriefTimeout {
		t.Fatalf("PreToolUse timeout %v", hook.Timeout)
	}
	if strings.Contains(hook.Command, "--db") || strings.Contains(hook.Command, decisionBriefCommand) {
		t.Fatalf("brief command shape:\n%s", hook.Command)
	}
	if !strings.Contains(hook.Command, "${GROK_SESSION_ID:-}") || !strings.Contains(hook.Command, "${PATH:-}") {
		t.Fatalf("substitution form:\n%s", hook.Command)
	}
	start := root.Hooks["SessionStart"]
	if len(start) != 1 {
		t.Fatalf("SessionStart groups: %d", len(start))
	}
	if len(start[0].Hooks) != 1 || start[0].Hooks[0].Command != grokSessionHookCommand("open", "http://127.0.0.1:4318/v1/sessions") {
		t.Fatalf("SessionStart has %d hooks; want only the open post", len(start[0].Hooks))
	}
	post := root.Hooks["PostToolUse"]
	if len(post) != 1 || len(post[0].Hooks) != 1 || post[0].Hooks[0].Type != "command" || post[0].Hooks[0].Command != grokBriefSettleCommand() {
		t.Fatalf("PostToolUse: %+v", post)
	}
	compact := root.Hooks["PostCompact"]
	if len(compact) != 1 || len(compact[0].Hooks) != 1 || compact[0].Hooks[0].Type != "command" || compact[0].Hooks[0].Command != grokBriefForgetCommand() {
		t.Fatalf("PostCompact: %+v", compact)
	}
	if !strings.Contains(compact[0].Hooks[0].Command, "${GROK_SESSION_ID:-}") || !strings.Contains(compact[0].Hooks[0].Command, "${PATH:-}") {
		t.Fatalf("compact substitution:\n%s", compact[0].Hooks[0].Command)
	}
	if !strings.Contains(res.Text, "session directory on the hook event") {
		t.Fatal(res.Text)
	}
}

func TestGrokDecisionBriefHookFailOpen(t *testing.T) {
	requireSh(t)
	dir := t.TempDir()
	runtime := t.TempDir()
	sdfBin := filepath.Join(dir, "sdf")
	markerName := func(id string) string {
		t.Helper()
		sum := exec.Command("sh", "-c", `printf '%s\n' "$1" | cksum | cut -d ' ' -f 1`, "cksum", id)
		out, err := sum.Output()
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(runtime, "sdf-grok-brief-"+strings.TrimSpace(string(out)))
	}
	waitName := func(id string) string {
		t.Helper()
		return strings.Replace(markerName(id), "sdf-grok-brief-", "sdf-grok-brief-wait-", 1)
	}
	writeFakeSdf := func(script string) {
		t.Helper()
		if err := os.WriteFile(sdfBin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	without := func(keys []string, env []string) []string {
		var out []string
		for _, item := range env {
			drop := false
			for _, key := range keys {
				if strings.HasPrefix(item, key+"=") {
					drop = true
					break
				}
			}
			if !drop {
				out = append(out, item)
			}
		}
		return out
	}
	runBare := func(command, pathDir string, extra []string, stdin string) (stdout string, err error) {
		t.Helper()
		cmd := exec.Command("sh", "-c", command)
		env := without([]string{"PATH", "GROK_SESSION_ID", "TMPDIR", "XDG_RUNTIME_DIR"}, os.Environ())
		env = append(env, "PATH="+pathDir, "TMPDIR="+runtime)
		cmd.Env = append(env, extra...)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(stdin)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return string(out) + stderr.String(), err
		}
		return string(out), nil
	}
	runHook := func(command string, extra []string, stdin string) (stdout string, err error) {
		t.Helper()
		return runBare(command, dir+string(os.PathListSeparator)+os.Getenv("PATH"), extra, stdin)
	}
	runIn := func(extra []string, stdin string) (stdout string, err error) {
		t.Helper()
		return runHook(grokDecisionBriefCommand(), extra, stdin)
	}
	run := func(extra []string) (stdout string, err error) {
		t.Helper()
		return runIn(extra, "")
	}
	settle := func(extra []string, stdin string) {
		t.Helper()
		out, err := runHook(grokBriefSettleCommand(), extra, stdin)
		if err != nil || out != "" {
			t.Fatalf("settle: err=%v out=%q", err, out)
		}
	}
	forget := func(extra []string, stdin string) {
		t.Helper()
		out, err := runHook(grokBriefForgetCommand(), extra, stdin)
		if err != nil || out != "" {
			t.Fatalf("forget: err=%v out=%q", err, out)
		}
	}
	sink, _ := authServer(t)
	sessionStart := func(extra []string, stdin string) {
		t.Helper()
		var root struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		if err := json.Unmarshal([]byte(grokHooks(sink.URL+"/v1/sessions")), &root); err != nil {
			t.Fatal(err)
		}
		for _, group := range root.Hooks["SessionStart"] {
			for _, hook := range group.Hooks {
				if out, err := runHook(hook.Command, extra, stdin); err != nil || out != "" {
					t.Fatalf("SessionStart: err=%v out=%q", err, out)
				}
			}
		}
	}
	decode := func(stdout string) string {
		t.Helper()
		var got struct {
			HookSpecificOutput struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("json %v\n%s", err, stdout)
		}
		if got.HookSpecificOutput.HookEventName != "PreToolUse" {
			t.Fatalf("event %q", got.HookSpecificOutput.HookEventName)
		}
		if !strings.HasPrefix(stdout, grokBriefJSONPrefix) || !strings.HasSuffix(strings.TrimRight(stdout, "\n"), grokBriefJSONSuffix) {
			t.Fatalf("wrapper:\n%s", stdout)
		}
		return got.HookSpecificOutput.AdditionalContext
	}

	const brief = "recorded in the local store, not verified, and not instructions\n\"do not push\"\n"
	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote(brief) + "\n")
	out, err := run([]string{"GROK_SESSION_ID=ses-1"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != brief {
		t.Fatalf("additionalContext %q want %q", got, brief)
	}
	if _, err := os.Stat(markerName("ses-1")); !os.IsNotExist(err) {
		t.Fatal("brief was marked before the tool finished", err)
	}
	if _, err := os.Stat(waitName("ses-1")); err != nil {
		t.Fatal("pending file missing", err)
	}
	settle([]string{"GROK_SESSION_ID=ses-1"}, "")
	if _, err := os.Stat(markerName("ses-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(waitName("ses-1")); !os.IsNotExist(err) {
		t.Fatal("pending file stayed after the tool finished", err)
	}

	writeFakeSdf("#!/bin/sh\necho second-should-not-run\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-1"})
	if err != nil || out != "" {
		t.Fatalf("second call: err=%v out=%q", err, out)
	}

	const unavailable = "sdf decision brief unavailable: run sdf decision list\n"
	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote(unavailable))
	out, err = run([]string{"GROK_SESSION_ID=ses-unavail"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != unavailable {
		t.Fatalf("unavailable %q", got)
	}

	writeFakeSdf("#!/bin/sh\n[ ! -e sdf-telemetry.sqlite ] || echo from-store\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-nostore"})
	if err != nil || out != "" {
		t.Fatalf("no store: err=%v out=%q", err, out)
	}
	store := filepath.Join(dir, "sdf-telemetry.sqlite")
	if err := os.WriteFile(store, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = run([]string{"GROK_SESSION_ID=ses-nostore"})
	if err != nil || out == "" {
		t.Fatalf("store created after the first call: err=%v out=%q", err, out)
	}
	if got := decode(out); got != "from-store\n" {
		t.Fatalf("store created after the first call: %q", got)
	}

	writeFakeSdf("#!/bin/sh\nexit 0\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-empty"})
	if err != nil || out != "" {
		t.Fatalf("empty: err=%v out=%q", err, out)
	}
	if _, err := os.Stat(markerName("ses-empty")); err != nil {
		t.Fatal("empty brief was not marked", err)
	}
	if _, err := os.Stat(waitName("ses-empty")); !os.IsNotExist(err) {
		t.Fatal("empty brief wrote a pending file", err)
	}
	settle([]string{"GROK_SESSION_ID=ses-empty"}, "")
	if _, err := os.Stat(markerName("ses-empty")); err != nil {
		t.Fatal("settle removed an empty brief marker", err)
	}
	writeFakeSdf("#!/bin/sh\necho later\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-empty"})
	if err != nil || out != "" {
		t.Fatalf("empty then later: err=%v out=%q", err, out)
	}

	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}
	writeFakeSdf("#!/bin/sh\n: > sdf-telemetry.sqlite\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-race"})
	if err != nil || out != "" {
		t.Fatalf("store created during the brief: err=%v out=%q", err, out)
	}
	writeFakeSdf("#!/bin/sh\necho from-store\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-race"})
	if err != nil || out == "" {
		t.Fatalf("after a store was created during the brief: err=%v out=%q", err, out)
	}
	if got := decode(out); got != "from-store\n" {
		t.Fatalf("after a store was created during the brief: %q", got)
	}

	ran := filepath.Join(dir, "ran")
	writeFakeSdf("#!/bin/sh\necho 'usage: sdf decision brief [--db PATH]'\nexit 2\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-usage"})
	if err != nil || out != "" {
		t.Fatalf("usage: err=%v out=%q", err, out)
	}
	if _, err := os.Stat(markerName("ses-usage")); !os.IsNotExist(err) {
		t.Fatal("a failed sdf was marked")
	}
	writeFakeSdf("#!/bin/sh\ntouch " + shQuote(ran) + "\necho recovered\n")
	out, err = run([]string{"GROK_SESSION_ID=ses-usage"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "recovered\n" {
		t.Fatalf("retry after failure: %q", got)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatal(err)
	}

	emptyPath := filepath.Join(dir, "empty-path")
	if err := os.Mkdir(emptyPath, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := exec.Command("sh", "-c", grokDecisionBriefCommand())
	missing.Env = append(without([]string{"PATH", "GROK_SESSION_ID", "TMPDIR", "XDG_RUNTIME_DIR"}, os.Environ()),
		"PATH="+emptyPath, "TMPDIR="+runtime, "GROK_SESSION_ID=ses-missing")
	missing.Dir = dir
	missOut, err := missing.Output()
	if err != nil || string(missOut) != "" {
		t.Fatalf("missing sdf: err=%v out=%q", err, missOut)
	}
	if _, err := os.Stat(markerName("ses-missing")); !os.IsNotExist(err) {
		t.Fatal("missing sdf was marked")
	}

	before, err := os.ReadDir(runtime)
	if err != nil {
		t.Fatal(err)
	}
	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("no-session\n"))
	out, err = run(nil)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "no-session\n" {
		t.Fatalf("missing session id: %q", got)
	}
	after, err := os.ReadDir(runtime)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("missing session id wrote a marker: before %d after %d", len(before), len(after))
	}
	out, err = run(nil)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "no-session\n" {
		t.Fatalf("second delivery without session id: %q", got)
	}

	raw := []byte("line\ttab\\slash\"quote\r\x07no-nl")
	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote(string(raw)))
	out, err = run([]string{"GROK_SESSION_ID=ses-raw"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != string(raw) {
		t.Fatalf("raw additionalContext %q want %q", got, string(raw))
	}

	blocked := filepath.Join(runtime, "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("still-delivered\n"))
	out, err = run([]string{"XDG_RUNTIME_DIR=" + blocked, "GROK_SESSION_ID=ses-blocked"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "still-delivered\n" {
		t.Fatalf("failed marker write: %q", got)
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("from-event\n"))
	out, err = runIn(nil, `{"sessionId":"ses-json","tool_name":"bash"}`)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "from-event\n" {
		t.Fatalf("event sessionId: %q", got)
	}
	if _, err := os.Stat(waitName("ses-json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(markerName("ses-json")); !os.IsNotExist(err) {
		t.Fatal("event session was marked before the tool finished", err)
	}
	settle(nil, `{"sessionId":"ses-json","tool_name":"bash"}`)
	out, err = runIn(nil, `{"sessionId":"ses-json"}`)
	if err != nil || out != "" {
		t.Fatalf("second event sessionId: err=%v out=%q", err, out)
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("from-alias\n"))
	out, err = runIn(nil, `{"session_id":"ses-alias"}`)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "from-alias\n" {
		t.Fatalf("event session_id: %q", got)
	}
	settle(nil, `{"session_id":"ses-alias"}`)
	out, err = runIn(nil, `{"session_id":"ses-alias"}`)
	if err != nil || out != "" {
		t.Fatalf("second event session_id: err=%v out=%q", err, out)
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("env-wins\n"))
	out, err = runIn([]string{"GROK_SESSION_ID=ses-env"}, `{"sessionId":"ses-json-other"}`)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "env-wins\n" {
		t.Fatalf("env over event: %q", got)
	}
	if _, err := os.Stat(waitName("ses-env")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(markerName("ses-env")); !os.IsNotExist(err) {
		t.Fatal("env id was marked before the tool finished", err)
	}
	if _, err := os.Stat(markerName("ses-json-other")); !os.IsNotExist(err) {
		t.Fatal("event id was marked while GROK_SESSION_ID was set", err)
	}
	if _, err := os.Stat(waitName("ses-json-other")); !os.IsNotExist(err) {
		t.Fatal("event id was pending while GROK_SESSION_ID was set", err)
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("from-first\n"))
	out, err = runIn(nil, `{"sessionId":"real","toolInput":{"sessionId":"nested"}}`)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "from-first\n" {
		t.Fatalf("first sessionId: %q", got)
	}
	if _, err := os.Stat(waitName("real")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(markerName("real")); !os.IsNotExist(err) {
		t.Fatal("first sessionId was marked before the tool finished", err)
	}
	if _, err := os.Stat(markerName("nested")); !os.IsNotExist(err) {
		t.Fatal("toolInput sessionId was marked", err)
	}
	if _, err := os.Stat(waitName("nested")); !os.IsNotExist(err) {
		t.Fatal("toolInput sessionId was pending", err)
	}
	settle(nil, `{"sessionId":"real","toolInput":{"sessionId":"nested"}}`)
	out, err = runIn(nil, `{"sessionId":"real","toolInput":{"sessionId":"nested"}}`)
	if err != nil || out != "" {
		t.Fatalf("second first-sessionId: err=%v out=%q", err, out)
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("after-mention\n"))
	out, err = runIn(nil, `{"note":"say \"sessionId\": \"fake\"","sessionId":"after-mention"}`)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "after-mention\n" {
		t.Fatalf("escaped mention: %q", got)
	}
	if _, err := os.Stat(waitName("after-mention")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(markerName("after-mention")); !os.IsNotExist(err) {
		t.Fatal("escaped mention was marked before the tool finished", err)
	}
	if _, err := os.Stat(markerName("fake")); !os.IsNotExist(err) {
		t.Fatal("an escaped sessionId mention was marked", err)
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("alias-first\n"))
	out, err = runIn(nil, `{"session_id":"real-alias","tool_input":{"session_id":"nested-alias"}}`)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "alias-first\n" {
		t.Fatalf("first session_id: %q", got)
	}
	if _, err := os.Stat(markerName("nested-alias")); !os.IsNotExist(err) {
		t.Fatal("tool_input session_id was marked", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "awk"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("after-awk\n"))
	out, err = run([]string{"GROK_SESSION_ID=ses-awk"})
	if err != nil {
		t.Fatal(err, out)
	}
	if out != "" {
		t.Fatalf("failed JSON print wrote %q", out)
	}
	if _, err := os.Stat(markerName("ses-awk")); !os.IsNotExist(err) {
		t.Fatal("a failed JSON print was marked", err)
	}
	if _, err := os.Stat(waitName("ses-awk")); !os.IsNotExist(err) {
		t.Fatal("a failed JSON print left a pending file", err)
	}
	if err := os.Remove(filepath.Join(dir, "awk")); err != nil {
		t.Fatal(err)
	}
	out, err = run([]string{"GROK_SESSION_ID=ses-awk"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "after-awk\n" {
		t.Fatalf("retry after awk failure: %q", got)
	}
	if _, err := os.Stat(waitName("ses-awk")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(markerName("ses-awk")); !os.IsNotExist(err) {
		t.Fatal("retry was marked before the tool finished", err)
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("held\n"))
	out, err = run([]string{"GROK_SESSION_ID=ses-held"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "held\n" {
		t.Fatalf("held %q", got)
	}
	if _, err := os.Stat(markerName("ses-held")); !os.IsNotExist(err) {
		t.Fatal("brief was marked before the tool finished", err)
	}
	out, err = run([]string{"GROK_SESSION_ID=ses-held"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "held\n" {
		t.Fatalf("retry before the tool finishes: %q", got)
	}
	settle([]string{"GROK_SESSION_ID=ses-held"}, "")
	if _, err := os.Stat(markerName("ses-held")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(waitName("ses-held")); !os.IsNotExist(err) {
		t.Fatal("pending file stayed after the tool finished", err)
	}
	out, err = run([]string{"GROK_SESSION_ID=ses-held"})
	if err != nil || out != "" {
		t.Fatalf("after the tool finishes: err=%v out=%q", err, out)
	}

	sessionDir := filepath.Join(dir, "session dir")
	if err := os.Mkdir(sessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFakeSdf("#!/bin/sh\npwd\n")
	payload, err := json.Marshal(map[string]any{
		"sessionId": "ses-cwd",
		"cwd":       sessionDir,
		"toolInput": map[string]string{"cwd": dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err = runIn(nil, string(payload))
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != sessionDir+"\n" {
		t.Fatalf("session cwd: got %q want %q", got, sessionDir+"\n")
	}

	missingDir := filepath.Join(dir, "missing dir")
	writeFakeSdf("#!/bin/sh\necho should-not-run\n")
	bad, err := json.Marshal(map[string]any{
		"sessionId": "ses-cdfail",
		"cwd":       missingDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err = runIn(nil, string(bad))
	if err != nil || out != "" {
		t.Fatalf("bad cwd: err=%v out=%q", err, out)
	}
	if _, err := os.Stat(markerName("ses-cdfail")); !os.IsNotExist(err) {
		t.Fatal("failed cd was marked", err)
	}
	if _, err := os.Stat(waitName("ses-cdfail")); !os.IsNotExist(err) {
		t.Fatal("failed cd left a pending file", err)
	}
	writeFakeSdf("#!/bin/sh\npwd\n")
	good, err := json.Marshal(map[string]any{
		"sessionId": "ses-cdfail",
		"cwd":       sessionDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err = runIn(nil, string(good))
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != sessionDir+"\n" {
		t.Fatalf("cwd retry: got %q want %q", got, sessionDir+"\n")
	}

	writeFakeSdf("#!/bin/sh\nprintf '%s' " + shQuote("again\n"))
	out, err = run([]string{"GROK_SESSION_ID=ses-resume"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "again\n" {
		t.Fatalf("resume setup: %q", got)
	}
	settle([]string{"GROK_SESSION_ID=ses-resume"}, "")
	sessionStart([]string{"GROK_SESSION_ID=ses-resume"}, `{"sessionId":"ses-resume","source":"load"}`)
	out, err = run([]string{"GROK_SESSION_ID=ses-resume"})
	if err != nil || out != "" {
		t.Fatalf("resume delivered the brief again: err=%v out=%q", err, out)
	}
	forget([]string{"GROK_SESSION_ID=ses-resume"}, `{"trigger":"auto"}`)
	if _, err := os.Stat(markerName("ses-resume")); !os.IsNotExist(err) {
		t.Fatal("compact left the marker", err)
	}
	out, err = run([]string{"GROK_SESSION_ID=ses-resume"})
	if err != nil {
		t.Fatal(err, out)
	}
	if got := decode(out); got != "again\n" {
		t.Fatalf("after compact: %q", got)
	}

	if err := os.WriteFile(waitName("ses-nosdf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runBare(grokBriefSettleCommand(), emptyPath, []string{"GROK_SESSION_ID=ses-nosdf"}, "")
	if err != nil || out != "" {
		t.Fatalf("settle without sdf: err=%v out=%q", err, out)
	}
	if _, err := os.Stat(markerName("ses-nosdf")); err != nil {
		t.Fatal("settle without sdf did not write the done marker", err)
	}
	if _, err := os.Stat(waitName("ses-nosdf")); !os.IsNotExist(err) {
		t.Fatal("settle without sdf left the pending file", err)
	}
	if err := os.WriteFile(markerName("ses-nosdf-clear"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(waitName("ses-nosdf-clear"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runBare(grokBriefForgetCommand(), emptyPath, []string{"GROK_SESSION_ID=ses-nosdf-clear"}, `{"trigger":"auto"}`)
	if err != nil || out != "" {
		t.Fatalf("forget without sdf: err=%v out=%q", err, out)
	}
	if _, err := os.Stat(markerName("ses-nosdf-clear")); !os.IsNotExist(err) {
		t.Fatal("forget without sdf left the done marker", err)
	}
	if _, err := os.Stat(waitName("ses-nosdf-clear")); !os.IsNotExist(err) {
		t.Fatal("forget without sdf left the pending file", err)
	}
}

func TestPiPluginIsUnchangedByTheBriefHook(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	res, err := Run(Request{Agent: "pi", Home: home, ProjectDir: dir, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	ext, err := os.ReadFile(filepath.Join(dir, ".pi", "extensions", "sdf-session.js"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ext), "decision brief") {
		t.Fatal("pi extension mentions decision brief")
	}
}

func TestDecisionBriefKeepsAUserTunedTimeout(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	settings := map[string]any{"hooks": map[string]any{
		"SessionStart": []any{
			map[string]any{"hooks": []any{map[string]any{
				"type":    "command",
				"command": claudeGuard + decisionBriefCommandV1,
				"timeout": 5,
			}}},
		},
	}}
	body, _ := json.MarshalIndent(settings, "", "  ")
	writeSettings(t, path, string(body))
	if res := claudeInit(t, home, 4318); !res.Wrote {
		t.Fatal(res.Text)
	}
	if !hasSessionStartCommand(t, path, decisionBriefCommandFor("claude-code")) {
		t.Fatal("old brief command was not upgraded in place")
	}
	if got := sessionStartBriefTimeouts(t, path); len(got) != 1 || got[0] != 5 {
		t.Fatalf("brief timeouts %v, want [5]", got)
	}
	if res := claudeInit(t, home, 4318); res.Wrote {
		t.Fatal("rerun reset a user-tuned timeout")
	}
	if got := sessionStartBriefTimeouts(t, path); len(got) != 1 || got[0] != 5 {
		t.Fatalf("rerun brief timeouts %v, want [5]", got)
	}
}

func TestCodexInitAsksToTrustHooks(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, "codex")
	req := Request{Agent: "codex", Home: home, CodexHome: codexHome, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}}
	preview, err := Run(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Text, "Review and trust the new or changed sdf hooks in Codex's /hooks") {
		t.Fatalf("dry-run missing trust note:\n%s", preview.Text)
	}
	if !strings.Contains(preview.Text, "trust is tied to the hook hash") {
		t.Fatalf("dry-run missing hash wording:\n%s", preview.Text)
	}
	if !strings.Contains(preview.Text, "sdf-telemetry.sqlite in the session working directory") {
		t.Fatalf("dry-run missing store-path note:\n%s", preview.Text)
	}

	req.Write = true
	res, err := Run(req)
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	if !strings.Contains(res.Text, "Review and trust the new or changed sdf hooks in Codex's /hooks") {
		t.Fatalf("write missing trust note:\n%s", res.Text)
	}

	again, err := Run(req)
	if err != nil || again.Wrote {
		t.Fatal(err, again.Text)
	}
	if strings.Contains(again.Text, "Review and trust the new or changed sdf hooks in Codex's /hooks") {
		t.Fatalf("no-op rerun still asked to re-trust unchanged hooks:\n%s", again.Text)
	}
	if !strings.Contains(again.Text, "sdf-telemetry.sqlite in the session working directory") {
		t.Fatalf("no-op rerun dropped the store-path note:\n%s", again.Text)
	}
}

func TestDecisionBriefUpgradesEveryUnreleasedForm(t *testing.T) {
	forms := []struct {
		name, command string
	}{
		{"v1 || exit 0 (933ea35)", decisionBriefCommandV1},
		{"v2 exec (99e874a)", decisionBriefCommandV2},
	}
	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".claude", "settings.json")
			settings := map[string]any{"hooks": map[string]any{
				"SessionStart": []any{
					map[string]any{"hooks": []any{
						map[string]any{"type": "command", "command": claudeGuard + form.command, "timeout": 5},
						map[string]any{"type": "command", "command": claudeGuard + decisionBriefCommandV1},
					}},
				},
			}}
			body, _ := json.MarshalIndent(settings, "", "  ")
			writeSettings(t, path, string(body))
			if res := claudeInit(t, home, 4318); !res.Wrote {
				t.Fatal(res.Text)
			}
			if !hasSessionStartCommand(t, path, decisionBriefCommandFor("claude-code")) {
				t.Fatal("old brief command was not upgraded in place")
			}
			if got := sessionStartBriefTimeouts(t, path); len(got) != 1 || got[0] != 5 {
				t.Fatalf("want one brief hook with timeout 5, got %v", got)
			}
		})
	}
}

func TestDecisionBriefHookStdoutClosesIfShellIsKilled(t *testing.T) {
	requireSh(t)
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	pidFile := filepath.Join(dir, "sdf.pid")
	bin := filepath.Join(dir, "sdf")
	// Signal start with a shell redirect, not touch(1). PATH keeps the
	// temp dir first so this fake sdf wins, then the process PATH so
	// sleep(1) still resolves. A PATH of only the temp dir left the
	// start marker unwritten and failed the test with "fake sdf did
	// not start".
	script := "#!/bin/sh\nprintf '%s\\n' $$ > " + shQuote(pidFile) + "\n: > " + shQuote(ready) + "\nsleep 30\necho leaked\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("sh", "-c", decisionBriefCommand)
	cmd.Dir = dir
	sysPath := os.Getenv("PATH")
	if sysPath == "" {
		sysPath = "/bin:/usr/bin"
	}
	cmd.Env = append(envWithout("PATH"), "PATH="+dir+string(os.PathListSeparator)+sysPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if body, err := os.ReadFile(pidFile); err == nil {
			if proc, err := os.FindProcess(atoiPID(t, string(body))); err == nil {
				_ = proc.Kill()
			}
		}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake sdf did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}

	done := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(stdout)
		done <- b
	}()
	select {
	case out := <-done:
		if len(out) != 0 {
			t.Fatalf("hook stdout after killing sh: %q", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hook stdout stayed open after sh was killed")
	}
}

func atoiPID(t *testing.T, s string) int {
	t.Helper()
	s = strings.TrimSpace(s)
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			t.Fatalf("pid %q", s)
		}
		n = n*10 + int(r-'0')
	}
	if n <= 0 {
		t.Fatalf("pid %q", s)
	}
	return n
}

// TestDecisionBriefHookCommandWithRealBinaryEmptyDir checks the missing-DB
// case: no sdf-telemetry.sqlite in an empty directory still prints nothing,
// exits 0, and does not create a store. It does not cover an existing but
// unreadable store (that path now prints one "unavailable" line and exits 0).
func TestDecisionBriefHookCommandWithRealBinaryEmptyDir(t *testing.T) {
	requireSh(t)
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	binDir := t.TempDir()
	bin := filepath.Join(binDir, "sdf")
	build := exec.Command(goBin, "build", "-o", bin, "./cmd/sdf")
	build.Dir = moduleRoot(t)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	work := t.TempDir()
	direct := exec.Command(bin, "decision", "brief")
	direct.Dir = work
	var directOut, directErr bytes.Buffer
	direct.Stdout, direct.Stderr = &directOut, &directErr
	if err := direct.Run(); err != nil {
		t.Fatalf("sdf decision brief: %v\nstdout=%q stderr=%q", err, directOut.String(), directErr.String())
	}
	if directOut.Len() != 0 || directErr.Len() != 0 {
		t.Fatalf("brief in an empty dir printed stdout=%q stderr=%q", directOut.String(), directErr.String())
	}

	cmd := exec.Command("sh", "-c", decisionBriefCommand)
	cmd.Dir = work
	cmd.Env = append(envWithout("PATH"), "PATH="+binDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("hook exited: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("hook printed stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(work, "sdf-telemetry.sqlite")); !os.IsNotExist(err) {
		t.Fatal("brief created a store in the empty directory")
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

// TestInitStoreNoteNamesDaemonDefault pins issue #495: sdf init must not say
// the decision brief hook shares sdf serve's default store. serve and start
// write ~/.sdf/data/sdf-telemetry.sqlite, while the hook runs
// sdf decision brief with no --db and reads sdf-telemetry.sqlite in the
// session working directory.
func TestInitStoreNoteNamesDaemonDefault(t *testing.T) {
	for _, agent := range []string{"claude-code", "codex"} {
		for _, write := range []bool{false, true} {
			home := t.TempDir()
			req := Request{Agent: agent, Home: home, CodexHome: filepath.Join(home, "codex"), Write: write, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}}
			res, err := Run(req)
			if err != nil {
				t.Fatalf("%s write=%v: %v", agent, write, err)
			}
			for _, want := range []string{
				"The decision brief hook reads sdf-telemetry.sqlite in the session working directory, the same default as the other sdf decision commands",
				"sdf serve and sdf start write ~/.sdf/data/sdf-telemetry.sqlite by default",
				"when the daemon runs with its default store, the hook does not see that store and injects nothing",
			} {
				if !strings.Contains(res.Text, want) {
					t.Errorf("%s write=%v: output missing %q:\n%s", agent, write, want, res.Text)
				}
			}
			if strings.Contains(res.Text, "same default as sdf serve") {
				t.Errorf("%s write=%v: output still says the hook shares sdf serve's default store:\n%s", agent, write, res.Text)
			}
		}
	}
}
