package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// contentGatesOnNotice is the text sdf init shows now that content gates
// are on by default: the receiver keeps selective text, and the agent
// process has to be started again. The command must not edit serve.json.
func contentGatesOnNotice(t *testing.T, stdout string) {
	t.Helper()
	low := strings.ToLower(stdout)
	if strings.Contains(stdout, "--store-content") || strings.Contains(stdout, "--content") || !strings.Contains(low, "restart") {
		t.Fatalf("missing restart notice, or a removed content flag is still named:\n%s", stdout)
	}
}

func contentHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, key := range []string{
		"GROK_HOME", "CODEX_HOME", "QWEN_HOME",
		"QWEN_CODE_SYSTEM_SETTINGS_PATH", "QWEN_CODE_SYSTEM_DEFAULTS_PATH",
		"GROK_EXTERNAL_OTEL", "OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_LOG_USER_PROMPTS", "OTEL_LOG_ASSISTANT_RESPONSES",
		"OTEL_LOG_TOOL_DETAILS", "OTEL_LOG_TOOL_CONTENT",
		"GROK_INTERNAL_OTLP_TRACES_ENDPOINT", "GROK_INTERNAL_OTLP_HEADERS",
	} {
		t.Setenv(key, "")
	}
	return home
}

func writeServeJSON(t *testing.T, home string) (string, []byte) {
	t.Helper()
	path := filepath.Join(home, ".sdf", "config", "serve.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte("{\"host\":\"127.0.0.1\"}\n")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, body
}

func assertServeJSON(t *testing.T, path string, body []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(body) {
		t.Fatalf("serve.json changed: %q", got)
	}
}

func boolAssign(body, key string) (value string, ok bool) {
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#") {
			continue
		}
		field, rest, cut := strings.Cut(trim, "=")
		if !cut || strings.TrimSpace(field) != key {
			continue
		}
		val := strings.TrimSpace(rest)
		if i := strings.Index(val, "#"); i >= 0 {
			val = strings.TrimSpace(val[:i])
		}
		return val, true
	}
	return "", false
}

func assertTOMLBool(t *testing.T, body, key string, want bool) {
	t.Helper()
	got, ok := boolAssign(body, key)
	wantText := "false"
	if want {
		wantText = "true"
	}
	if !ok || got != wantText {
		t.Fatalf("%s = %q, want %s\n%s", key, got, wantText, body)
	}
}

var grokContentKeys = []string{
	"otel_log_user_prompts",
	"otel_log_assistant_responses",
	"otel_log_tool_details",
	"otel_log_tool_content",
}

var claudeContentEnv = []string{
	"OTEL_LOG_USER_PROMPTS",
	"OTEL_LOG_TOOL_DETAILS",
	"OTEL_LOG_TOOL_CONTENT",
}

func claudeEnvMap(t *testing.T, path string) map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(mustRead(t, path)), &root); err != nil {
		t.Fatal(err)
	}
	env, _ := root["env"].(map[string]any)
	if env == nil {
		t.Fatalf("env missing in %s", mustRead(t, path))
	}
	return env
}

func TestInitContentHelpAndPi(t *testing.T) {
	help := run(t, "init", "--help")
	if help.code != 0 || strings.Contains(help.stdout, "--content") || strings.Contains(help.stdout, "--store-content") {
		t.Fatalf("help: %d\n%s", help.code, help.stdout)
	}
	home := contentHome(t)
	pi := run(t, "init", "pi", "--content")
	if pi.code != 2 || !strings.Contains(pi.stderr, "--content is removed") {
		t.Fatalf("pi: %d %s %s", pi.code, pi.stdout, pi.stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Fatal("pi --content wrote a file")
	}
	missing := run(t, "init", "--content")
	if missing.code != 2 || !strings.Contains(missing.stderr, "--content is removed") {
		t.Fatalf("no agent: %d %s", missing.code, missing.stderr)
	}
	printed := run(t, "init", "pi")
	if printed.code != 0 || strings.Contains(printed.stdout, "logPrompts") || strings.Contains(printed.stdout, "log_user_prompt") {
		t.Fatalf("pi print: %d %s %s", printed.code, printed.stdout, printed.stderr)
	}
}

func TestInitFreshWriteLeavesContentOff(t *testing.T) {
	home := contentHome(t)
	servePath, serveBody := writeServeJSON(t, home)

	grok := run(t, "init", "grok", "--write")
	if grok.code != 0 {
		t.Fatalf("grok: %d %s %s", grok.code, grok.stdout, grok.stderr)
	}
	grokConfig := mustRead(t, filepath.Join(home, ".grok", "config.toml"))
	for _, key := range grokContentKeys {
		assertTOMLBool(t, grokConfig, key, true)
	}

	codex := run(t, "init", "codex", "--write")
	if codex.code != 0 {
		t.Fatalf("codex: %d %s %s", codex.code, codex.stdout, codex.stderr)
	}
	assertTOMLBool(t, mustRead(t, filepath.Join(home, ".codex", "config.toml")), "log_user_prompt", true)

	qwen := run(t, "init", "qwen", "--write")
	if qwen.code != 0 {
		t.Fatalf("qwen: %d %s %s", qwen.code, qwen.stdout, qwen.stderr)
	}
	var qwenRoot map[string]any
	if err := json.Unmarshal([]byte(mustRead(t, filepath.Join(home, ".qwen", "settings.json"))), &qwenRoot); err != nil {
		t.Fatal(err)
	}
	tel, _ := qwenRoot["telemetry"].(map[string]any)
	if tel["logPrompts"] != true {
		t.Fatalf("logPrompts %#v", tel["logPrompts"])
	}

	claude := run(t, "init", "claude-code", "--write")
	if claude.code != 0 {
		t.Fatalf("claude: %d %s %s", claude.code, claude.stdout, claude.stderr)
	}
	env := claudeEnvMap(t, filepath.Join(home, ".claude", "settings.json"))
	for _, key := range claudeContentEnv {
		if env[key] != "1" {
			t.Fatalf("fresh claude env %s = %#v, want \"1\"", key, env[key])
		}
	}
	assertServeJSON(t, servePath, serveBody)
}

func TestInitContentWriteOnExistingTableStaysOn(t *testing.T) {
	home := contentHome(t)
	servePath, serveBody := writeServeJSON(t, home)

	grokPath := filepath.Join(home, ".grok", "config.toml")
	if err := os.MkdirAll(filepath.Dir(grokPath), 0o700); err != nil {
		t.Fatal(err)
	}
	grokBefore := "# keep me\nmodel = \"stay\"\n\n[telemetry]\notel_enabled = false\notel_endpoint = \"http://example:9\"\n# user comment\ncustom_key = \"keep\"\n"
	if err := os.WriteFile(grokPath, []byte(grokBefore), 0o600); err != nil {
		t.Fatal(err)
	}

	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o700); err != nil {
		t.Fatal(err)
	}
	codexBefore := "model = \"stay\"\n\n[otel]\nenvironment = \"prod\"\nlog_user_prompt = false\nexporter = \"none\"\n"
	if err := os.WriteFile(codexPath, []byte(codexBefore), 0o600); err != nil {
		t.Fatal(err)
	}

	qwenPath := filepath.Join(home, ".qwen", "settings.json")
	if err := os.MkdirAll(filepath.Dir(qwenPath), 0o700); err != nil {
		t.Fatal(err)
	}
	qwenBefore := "{\n  \"theme\": \"dark\",\n  \"telemetry\": {\n    \"enabled\": false,\n    \"logPrompts\": false,\n    \"target\": \"local\"\n  }\n}\n"
	if err := os.WriteFile(qwenPath, []byte(qwenBefore), 0o600); err != nil {
		t.Fatal(err)
	}

	claudePath := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(claudePath), 0o700); err != nil {
		t.Fatal(err)
	}
	claudeBefore := "{\n  \"model\": \"keep\",\n  \"env\": {\n    \"FOO\": \"bar\",\n    \"OTEL_LOG_USER_PROMPTS\": \"0\"\n  }\n}\n"
	if err := os.WriteFile(claudePath, []byte(claudeBefore), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, agent := range []string{"grok", "codex", "qwen", "claude-code"} {
		out := run(t, "init", agent, "--write")
		if out.code != 0 {
			t.Fatalf("%s: %d %s %s", agent, out.code, out.stdout, out.stderr)
		}
		contentGatesOnNotice(t, out.stdout)
	}

	grokBody := mustRead(t, grokPath)
	for _, key := range grokContentKeys {
		assertTOMLBool(t, grokBody, key, true)
	}
	for _, keep := range []string{"# keep me", "model = \"stay\"", "otel_enabled = false", "otel_endpoint = \"http://example:9\"", "# user comment", "custom_key = \"keep\""} {
		if !strings.Contains(grokBody, keep) {
			t.Fatalf("grok lost %q\n%s", keep, grokBody)
		}
	}

	codexBody := mustRead(t, codexPath)
	assertTOMLBool(t, codexBody, "log_user_prompt", true)
	for _, keep := range []string{"model = \"stay\"", "environment = \"prod\"", "exporter = \"none\""} {
		if !strings.Contains(codexBody, keep) {
			t.Fatalf("codex lost %q\n%s", keep, codexBody)
		}
	}

	var qwenRoot map[string]any
	if err := json.Unmarshal([]byte(mustRead(t, qwenPath)), &qwenRoot); err != nil {
		t.Fatal(err)
	}
	if qwenRoot["theme"] != "dark" {
		t.Fatalf("theme %#v", qwenRoot["theme"])
	}
	tel, _ := qwenRoot["telemetry"].(map[string]any)
	if tel["logPrompts"] != true || tel["target"] != "local" {
		t.Fatalf("telemetry %#v", tel)
	}

	var claudeRoot map[string]any
	if err := json.Unmarshal([]byte(mustRead(t, claudePath)), &claudeRoot); err != nil {
		t.Fatal(err)
	}
	if claudeRoot["model"] != "keep" {
		t.Fatalf("model %#v", claudeRoot["model"])
	}
	env, _ := claudeRoot["env"].(map[string]any)
	if env["FOO"] != "bar" {
		t.Fatalf("FOO %#v", env["FOO"])
	}
	for _, key := range claudeContentEnv {
		if env[key] != "1" {
			t.Fatalf("%s = %#v, want \"1\"", key, env[key])
		}
	}
	assertServeJSON(t, servePath, serveBody)

	grokSnap := mustRead(t, grokPath)
	codexSnap := mustRead(t, codexPath)
	qwenSnap := mustRead(t, qwenPath)
	claudeSnap := mustRead(t, claudePath)
	for _, agent := range []string{"grok", "codex", "qwen", "claude-code"} {
		out := run(t, "init", agent, "--write")
		if out.code != 0 {
			t.Fatalf("second %s: %d %s %s", agent, out.code, out.stdout, out.stderr)
		}
	}
	if got := mustRead(t, grokPath); got != grokSnap {
		t.Fatalf("second grok init changed the file:\n%s", got)
	}
	if got := mustRead(t, codexPath); got != codexSnap {
		t.Fatalf("second codex init changed the file:\n%s", got)
	}
	if got := mustRead(t, qwenPath); got != qwenSnap {
		t.Fatalf("second qwen init changed the file:\n%s", got)
	}
	if got := mustRead(t, claudePath); got != claudeSnap {
		t.Fatalf("second claude init changed the file:\n%s", got)
	}
	assertServeJSON(t, servePath, serveBody)
}

func TestInitContentDryRunPrintsOnValues(t *testing.T) {
	home := contentHome(t)
	servePath, serveBody := writeServeJSON(t, home)

	grokPath := filepath.Join(home, ".grok", "config.toml")
	if err := os.MkdirAll(filepath.Dir(grokPath), 0o700); err != nil {
		t.Fatal(err)
	}
	grokBefore := "[telemetry]\notel_enabled = false\n"
	if err := os.WriteFile(grokPath, []byte(grokBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o700); err != nil {
		t.Fatal(err)
	}
	codexBefore := "[otel]\nlog_user_prompt = false\n"
	if err := os.WriteFile(codexPath, []byte(codexBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	qwenPath := filepath.Join(home, ".qwen", "settings.json")
	if err := os.MkdirAll(filepath.Dir(qwenPath), 0o700); err != nil {
		t.Fatal(err)
	}
	qwenBefore := "{\"telemetry\":{\"logPrompts\":false}}\n"
	if err := os.WriteFile(qwenPath, []byte(qwenBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	claudePath := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(claudePath), 0o700); err != nil {
		t.Fatal(err)
	}
	claudeBefore := "{\"env\":{\"FOO\":\"bar\"}}\n"
	if err := os.WriteFile(claudePath, []byte(claudeBefore), 0o600); err != nil {
		t.Fatal(err)
	}

	grok := run(t, "init", "grok")
	if grok.code != 0 {
		t.Fatalf("grok: %d %s %s", grok.code, grok.stdout, grok.stderr)
	}
	contentGatesOnNotice(t, grok.stdout)
	for _, key := range grokContentKeys {
		if !strings.Contains(grok.stdout, key+" = true") {
			t.Fatalf("grok dry-run missing %s = true\n%s", key, grok.stdout)
		}
	}
	if mustRead(t, grokPath) != grokBefore {
		t.Fatal("grok dry-run wrote the file")
	}

	codex := run(t, "init", "codex")
	if codex.code != 0 || !strings.Contains(codex.stdout, "log_user_prompt = true") {
		t.Fatalf("codex: %d %s %s", codex.code, codex.stdout, codex.stderr)
	}
	contentGatesOnNotice(t, codex.stdout)
	if mustRead(t, codexPath) != codexBefore {
		t.Fatal("codex dry-run wrote the file")
	}

	qwen := run(t, "init", "qwen")
	if qwen.code != 0 || !strings.Contains(qwen.stdout, `"logPrompts": true`) {
		t.Fatalf("qwen: %d %s %s", qwen.code, qwen.stdout, qwen.stderr)
	}
	contentGatesOnNotice(t, qwen.stdout)
	if mustRead(t, qwenPath) != qwenBefore {
		t.Fatal("qwen dry-run wrote the file")
	}

	claude := run(t, "init", "claude-code")
	if claude.code != 0 {
		t.Fatalf("claude: %d %s %s", claude.code, claude.stdout, claude.stderr)
	}
	contentGatesOnNotice(t, claude.stdout)
	for _, key := range claudeContentEnv {
		if !strings.Contains(claude.stdout, key+"=1") {
			t.Fatalf("claude dry-run missing %s=1\n%s", key, claude.stdout)
		}
	}
	if mustRead(t, claudePath) != claudeBefore {
		t.Fatal("claude dry-run wrote the file")
	}
	assertServeJSON(t, servePath, serveBody)
}

func TestInitContentRollbackRestoresAndSkipsServeJSON(t *testing.T) {
	home := contentHome(t)
	servePath, serveBody := writeServeJSON(t, home)
	grokPath := filepath.Join(home, ".grok", "config.toml")
	if err := os.MkdirAll(filepath.Dir(grokPath), 0o700); err != nil {
		t.Fatal(err)
	}
	original := "model = \"keep\"\n\n[telemetry]\notel_enabled = true\ncustom_key = \"stay\"\n"
	if err := os.WriteFile(grokPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	wrote := run(t, "init", "grok", "--write")
	if wrote.code != 0 {
		t.Fatalf("%d %s %s", wrote.code, wrote.stdout, wrote.stderr)
	}
	body := mustRead(t, grokPath)
	for _, key := range grokContentKeys {
		assertTOMLBool(t, body, key, true)
	}
	if !strings.Contains(body, "custom_key = \"stay\"") {
		t.Fatalf("lost custom key\n%s", body)
	}
	assertServeJSON(t, servePath, serveBody)
	rolled := run(t, "init", "grok", "--rollback")
	if rolled.code != 0 || !strings.Contains(rolled.stdout, "restored "+grokPath) {
		t.Fatalf("%d %s %s", rolled.code, rolled.stdout, rolled.stderr)
	}
	if got := mustRead(t, grokPath); got != original {
		t.Fatalf("rollback: %q", got)
	}
	assertServeJSON(t, servePath, serveBody)
}
