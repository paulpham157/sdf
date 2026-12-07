package setup

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestPrintDoesNotWrite(t *testing.T) {
	home := t.TempDir()
	res, err := Run(Request{Agent: "claude-code", Home: home, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Wrote {
		t.Fatal("wrote")
	}
	if !strings.Contains(res.Text, "CLAUDE_CODE_ENABLE_TELEMETRY=1") || !strings.Contains(res.Text, "monitoring-usage") {
		t.Fatal(res.Text)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatal("settings appeared")
	}
}

func TestClaudeWriteMergesAndBacksUp(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("{\"theme\":\"dark\",\"env\":{\"OTHER\":\"keep\"}}\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Request{Agent: "claude-code", Home: home, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	if !strings.Contains(res.Text, "backup ") {
		t.Fatal(res.Text)
	}
	backup, err := os.ReadFile(path + ".sdf-bak")
	if err != nil || string(backup) != string(original) {
		t.Fatalf("backup %s %v", backup, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, `"OTHER": "keep"`) || !strings.Contains(text, `"theme": "dark"`) || !strings.Contains(text, `http://127.0.0.1:4318/v1/traces`) {
		t.Fatal(text)
	}
	again, err := Run(Request{Agent: "claude-code", Home: home, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || again.Wrote || !strings.Contains(again.Text, "already has these values") {
		t.Fatal(err, again.Text)
	}
	if _, err := os.Stat(path + ".sdf-bak." + "extra"); err == nil {
		t.Fatal("second backup")
	}
}

func TestInvalidJSONIsLeftAlone(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("{not json")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Run(Request{Agent: "claude-code", Home: home, Write: true})
	if err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatal(err)
	}
	body, readErr := os.ReadFile(path)
	if readErr != nil || string(body) != string(original) {
		t.Fatalf("%s %v", body, readErr)
	}
	if _, statErr := os.Stat(path + ".sdf-bak"); !os.IsNotExist(statErr) {
		t.Fatal("backup of refused file")
	}
}

func TestCodexWriteRefusesAnExistingTable(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, "codex")
	path := filepath.Join(codexHome, "config.toml")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("model = \"keep\"\n\n[otel]\nexporter = \"none\"\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true})
	if err != nil || !strings.Contains(res.Text, "already has an [otel] table") {
		t.Fatal(err, res.Text)
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != string(original) {
		t.Fatalf("%s", body)
	}
	fresh := filepath.Join(home, "fresh")
	created, err := Run(Request{Agent: "codex", Home: home, CodexHome: fresh, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !created.Wrote {
		t.Fatal(err, created.Text)
	}
	toml, err := os.ReadFile(filepath.Join(fresh, "config.toml"))
	if err != nil || !strings.Contains(string(toml), "http://127.0.0.1:4318/v1/logs") || !strings.Contains(string(toml), "config-reference") {
		t.Fatal(string(toml))
	}
}

func TestOpenCodeWriteIsASnippet(t *testing.T) {
	home := t.TempDir()
	res, err := Run(Request{Agent: "opencode", Home: home, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	if !strings.Contains(res.Text, "does not load that file") || !strings.Contains(res.Text, "OTEL_EXPORTER_OTLP_ENDPOINT='http://127.0.0.1:4318'") {
		t.Fatal(res.Text)
	}
	body, err := os.ReadFile(filepath.Join(home, ".config", "sdf", "opencode.env"))
	if err != nil || !strings.Contains(string(body), "export OTEL_EXPORTER_OTLP_ENDPOINT='http://127.0.0.1:4318'\n") {
		t.Fatal(string(body), err)
	}
}

func TestPiWriteMergesProjectSettingsAndInstallIsOptIn(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	path := filepath.Join(project, ".pi", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"theme\":\"dark\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ran := false
	res, err := Run(Request{
		Agent: "pi", Home: home, ProjectDir: project, Write: true,
		Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318, GRPCPort: 4317},
		RunInstall: func(context.Context) (string, error) {
			ran = true
			return "", nil
		},
	})
	if err != nil || !res.Wrote || ran {
		t.Fatal(err, res.Wrote, ran, res.Text)
	}
	if !strings.Contains(res.Text, "pi install npm:pi-otel") || !strings.Contains(res.Text, "http/json") || !strings.Contains(res.Text, "pass --install") {
		t.Fatal(res.Text)
	}
	body, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(body), `"theme": "dark"`) || !strings.Contains(string(body), `"protocol": "http/json"`) || !strings.Contains(string(body), `"spanNaming": "genai"`) {
		t.Fatal(string(body))
	}
	if _, err := os.Stat(path + ".sdf-bak"); err != nil {
		t.Fatal(err)
	}
	res, err = Run(Request{
		Agent: "pi", Home: home, ProjectDir: project, Write: true, Install: true,
		RunInstall: func(context.Context) (string, error) {
			ran = true
			return "installed\n", nil
		},
	})
	if err != nil || !ran || !strings.Contains(res.Text, "installed") {
		t.Fatal(err, res.Text)
	}
}

func TestPiGlobalWritesTheHomeFileAndLeavesTheProjectAlone(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	projectPath := filepath.Join(project, ".pi", "settings.json")
	if err := os.MkdirAll(filepath.Dir(projectPath), 0o755); err != nil {
		t.Fatal(err)
	}
	projectBody := []byte("{\"theme\":\"keep-project\"}\n")
	if err := os.WriteFile(projectPath, projectBody, 0o644); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(home, ".pi", "agent", "settings.json")
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("{\"theme\":\"dark\",\"other\":1}\n")
	if err := os.WriteFile(global, original, 0o644); err != nil {
		t.Fatal(err)
	}
	printed, err := Run(Request{Agent: "pi", Home: home, ProjectDir: project, Global: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || printed.Wrote || !strings.Contains(printed.Text, global) || !strings.Contains(printed.Text, "not written") {
		t.Fatal(err, printed.Wrote, printed.Text)
	}
	res, err := Run(Request{Agent: "pi", Home: home, ProjectDir: project, Global: true, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote || !strings.Contains(res.Text, "backup ") {
		t.Fatal(err, res.Text)
	}
	body, err := os.ReadFile(global)
	if err != nil || !strings.Contains(string(body), `"theme": "dark"`) || !strings.Contains(string(body), `"protocol": "http/json"`) || !strings.Contains(string(body), `"other": 1`) {
		t.Fatal(string(body), err)
	}
	backup, err := os.ReadFile(global + ".sdf-bak")
	if err != nil || string(backup) != string(original) {
		t.Fatalf("backup %s %v", backup, err)
	}
	left, err := os.ReadFile(projectPath)
	if err != nil || string(left) != string(projectBody) {
		t.Fatalf("project file changed: %s", left)
	}
	broken := []byte("{not json")
	if err := os.WriteFile(global, broken, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Run(Request{Agent: "pi", Home: home, ProjectDir: project, Global: true, Write: true})
	if err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatal(err)
	}
	got, err := os.ReadFile(global)
	if err != nil || string(got) != string(broken) {
		t.Fatalf("invalid JSON was changed: %s %v", got, err)
	}
	if _, err := Run(Request{Agent: "claude-code", Home: home, Global: true}); err == nil || !strings.Contains(err.Error(), "--global applies to pi") {
		t.Fatal(err)
	}
}

func TestProbeReportsHTTPAndLeavesGRPCClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	got := Probe(Endpoint{Host: host, HTTPPort: port, GRPCPort: 1})
	if !got.Reachable || !strings.Contains(got.HTTPStatus, "reachable") || !strings.Contains(got.Text, `"status":"ok"`) {
		t.Fatal(got)
	}
	if !strings.Contains(got.GRPCStatus, "not reachable") {
		t.Fatal(got.GRPCStatus)
	}
}

func TestGrokWriteReplacesOldSessionHook(t *testing.T) {
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	hookPath := filepath.Join(grokHome, "hooks", "sdf-session.json")
	if err := os.MkdirAll(filepath.Dir(hookPath), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "printf '%s' \"{\\\"tool\\\":\\\"grok-cli\\\"}\""}]},
      {"hooks": [{"type": "command", "command": "printf '%s' \"{\\\"tool\\\":\\\"grok-cli\\\"}\""}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": "sdf hook stop --agent grok", "timeout": 2}]}
    ]
  }
}
`
	if err := os.WriteFile(hookPath, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	hook, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(hook)
	if strings.Count(text, "SessionStart") != 1 || strings.Count(text, "SessionEnd") != 1 || strings.Count(text, `"Stop"`) != 1 {
		t.Fatalf("duplicate hooks:\n%s", text)
	}
	if strings.Contains(text, "grok-cli") || !strings.Contains(text, `tool\":\"grok\"`) || !strings.Contains(text, "sdf hook stop --agent grok") {
		t.Fatal(text)
	}
}

func TestGrokWriteAppendsTelemetryAndLeavesAnExistingTable(t *testing.T) {
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	path := filepath.Join(grokHome, "config.toml")
	if err := os.MkdirAll(grokHome, 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("model = \"keep\"\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	if !strings.Contains(res.Text, "GROK_EXTERNAL_OTEL=1") || !strings.Contains(res.Text, "http://127.0.0.1:4318") || !strings.Contains(res.Text, "backup ") {
		t.Fatal(res.Text)
	}
	body, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(body), "model = \"keep\"") || !strings.Contains(string(body), "otel_enabled = true") || !strings.Contains(string(body), "otel_endpoint = \"http://127.0.0.1:4318\"") {
		t.Fatal(string(body), err)
	}
	backup, err := os.ReadFile(path + ".sdf-bak")
	if err != nil || string(backup) != string(original) {
		t.Fatalf("backup %s %v", backup, err)
	}
	hook, err := os.ReadFile(filepath.Join(grokHome, "hooks", "sdf-session.json"))
	if err != nil || !strings.Contains(string(hook), "SessionStart") || !strings.Contains(string(hook), "SessionEnd") || !strings.Contains(string(hook), "GROK_SESSION_ID") || !strings.Contains(string(hook), `tool\":\"grok\"`) || strings.Contains(string(hook), "grok-cli") || !strings.Contains(string(hook), "/v1/sessions") {
		t.Fatal(string(hook), err)
	}
	again, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || again.Wrote || !strings.Contains(again.Text, "already has a [telemetry] table") || !strings.Contains(again.Text, "already has these values") {
		t.Fatal(err, again.Wrote, again.Text)
	}
	held := []byte("[telemetry]\notel_enabled = false\n")
	if err := os.WriteFile(path, held, 0o600); err != nil {
		t.Fatal(err)
	}
	kept, err := Run(Request{Agent: "grok", Home: home, GrokHome: grokHome, Write: true, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || kept.Wrote || !strings.Contains(kept.Text, "already has a [telemetry] table") {
		t.Fatal(err, kept.Wrote, kept.Text)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(held) {
		t.Fatalf("existing table changed: %s", after)
	}
}

func TestGrokConfiguredReadsEnvAndFile(t *testing.T) {
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	if err := os.MkdirAll(grokHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROK_EXTERNAL_OTEL", "1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	text, err := Configured(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !strings.Contains(text, "process env points at http://127.0.0.1:4318: true") || !strings.Contains(text, ": false") {
		t.Fatal(err, text)
	}
	if err := os.WriteFile(filepath.Join(grokHome, "config.toml"), []byte("[telemetry]\notel_endpoint = \"http://127.0.0.1:4318\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTEL_LOGS_EXPORTER", "")
	t.Setenv("OTEL_METRICS_EXPORTER", "")
	text, err = Configured(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || !strings.Contains(text, "pointing at http://127.0.0.1:4318: true") || !strings.Contains(text, "config.toml alone may not be enough") {
		t.Fatal(err, text)
	}
	t.Setenv("OTEL_LOGS_EXPORTER", "otlp")
	t.Setenv("OTEL_METRICS_EXPORTER", "otlp")
	text, err = Configured(Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}})
	if err != nil || strings.Contains(text, "config.toml alone may not be enough") {
		t.Fatal(err, text)
	}
}

// Grok's env_bool for GROK_EXTERNAL_OTEL is 1/true/yes/on (any case, trimmed).
// 2.0.13 turns the external stream on for those values (live check 2026-12-07).
func TestGrokConfiguredAcceptsGrokEnvTrueValues(t *testing.T) {
	home := t.TempDir()
	grokHome := filepath.Join(home, "grok")
	if err := os.MkdirAll(grokHome, 0o700); err != nil {
		t.Fatal(err)
	}
	req := Request{Agent: "grok", Home: home, GrokHome: grokHome, Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318}}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	t.Setenv("OTEL_LOGS_EXPORTER", "otlp")
	t.Setenv("OTEL_METRICS_EXPORTER", "otlp")
	for _, v := range []string{"1", "true", "TRUE", " yes ", "On", "yes", "on"} {
		t.Setenv("GROK_EXTERNAL_OTEL", v)
		text, err := Configured(req)
		if err != nil || !strings.Contains(text, "process env points at http://127.0.0.1:4318: true") {
			t.Fatalf("GROK_EXTERNAL_OTEL=%q should be on: err=%v\n%s", v, err, text)
		}
		if strings.Contains(text, "config.toml alone may not be enough") {
			t.Fatalf("GROK_EXTERNAL_OTEL=%q should satisfy grokExporterEnv:\n%s", v, text)
		}
	}
	if err := os.WriteFile(filepath.Join(grokHome, "config.toml"), []byte("[telemetry]\notel_endpoint = \"http://127.0.0.1:4318\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"yes", "on", "TRUE"} {
		t.Setenv("GROK_EXTERNAL_OTEL", v)
		text, err := Configured(req)
		if err != nil || strings.Contains(text, "config.toml alone may not be enough") {
			t.Fatalf("GROK_EXTERNAL_OTEL=%q with [telemetry] should satisfy grokExporterEnv: err=%v\n%s", v, err, text)
		}
	}
	for _, v := range []string{"", "0", "false", "FALSE", "no", " off ", "Off", "2", "enabled"} {
		t.Setenv("GROK_EXTERNAL_OTEL", v)
		text, err := Configured(req)
		if err != nil || !strings.Contains(text, "process env points at http://127.0.0.1:4318: false") {
			t.Fatalf("GROK_EXTERNAL_OTEL=%q should be off: err=%v\n%s", v, err, text)
		}
		if !strings.Contains(text, "config.toml alone may not be enough") {
			t.Fatalf("GROK_EXTERNAL_OTEL=%q should not satisfy grokExporterEnv:\n%s", v, text)
		}
	}
}

func TestInstallFlagIsPiOnly(t *testing.T) {
	_, err := Run(Request{Agent: "codex", Install: true, Home: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--install") {
		t.Fatal(err)
	}
}

func TestRunUnknownAgentListsCopilot(t *testing.T) {
	_, err := Run(Request{Agent: "not-an-agent", Home: t.TempDir()})
	if err == nil {
		t.Fatal("expected error")
	}
	want := `unknown agent "not-an-agent" (claude-code, codex, opencode, pi, qwen, grok, gemini, copilot, agy)`
	if err.Error() != want {
		t.Fatalf("got %q, want %q", err.Error(), want)
	}
}

func TestConfiguredUnknownAgentListsCopilot(t *testing.T) {
	_, err := Configured(Request{Agent: "not-an-agent", Home: t.TempDir()})
	if err == nil {
		t.Fatal("expected error")
	}
	want := `unknown agent "not-an-agent" (claude-code, codex, opencode, pi, qwen, grok, gemini, copilot, agy)`
	if err.Error() != want {
		t.Fatalf("got %q, want %q", err.Error(), want)
	}
}
