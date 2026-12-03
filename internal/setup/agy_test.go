package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func agyRequest(home string, write bool) Request {
	return Request{
		Agent: "agy", Home: home, ProjectDir: home, Write: write,
		Endpoint: Endpoint{Host: "127.0.0.1", HTTPPort: 4318, GRPCPort: 4317},
	}
}

func agyHooksPath(home string) string {
	return filepath.Join(home, ".gemini", "config", "hooks.json")
}

func readAgyHooks(t *testing.T, path string) map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatal(err, string(body))
	}
	return root
}

func TestAgyPrintDoesNotWrite(t *testing.T) {
	home := t.TempDir()
	res, err := Run(agyRequest(home, false))
	if err != nil || res.Wrote {
		t.Fatal(err, res.Wrote, res.Text)
	}
	for _, want := range []string{
		agyHooksPath(home),
		"sdf-agy",
		"SessionStart",
		"conversationId",
		`tool\":\"agy\"`,
		"not written",
		"trusted",
		"Restart",
	} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("missing %q\n%s", want, res.Text)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini")); !os.IsNotExist(err) {
		t.Fatal("print wrote ~/.gemini")
	}
}

func TestAgyWriteCreatesNamedSessionOpenBundle(t *testing.T) {
	home := t.TempDir()
	settings := filepath.Join(home, ".gemini", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	originalSettings := []byte(`{"theme":"GitHub","telemetry":{"enabled":true}}` + "\n")
	if err := os.WriteFile(settings, originalSettings, 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Run(agyRequest(home, true))
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	for _, want := range []string{"wrote ", "trusted", "Restart"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("missing %q\n%s", want, res.Text)
		}
	}

	root := readAgyHooks(t, agyHooksPath(home))
	bundle, ok := root["sdf-agy"].(map[string]any)
	if !ok {
		t.Fatalf("missing sdf-agy bundle: %#v", root)
	}
	handlers, ok := bundle["SessionStart"].([]any)
	if !ok || len(handlers) != 1 {
		t.Fatalf("SessionStart %#v", bundle["SessionStart"])
	}
	hook, ok := handlers[0].(map[string]any)
	if !ok {
		t.Fatal(handlers[0])
	}
	command, _ := hook["command"].(string)
	if !strings.Contains(command, "conversationId") {
		t.Fatalf("command should read conversationId:\n%s", command)
	}
	if !strings.Contains(command, `"tool":"agy"`) {
		t.Fatalf("command should post tool agy:\n%s", command)
	}
	if !strings.Contains(command, "http://127.0.0.1:4318/v1/sessions") {
		t.Fatalf("command should post to sessions:\n%s", command)
	}
	if !strings.Contains(command, `"edge":"open"`) {
		t.Fatalf("command should post open:\n%s", command)
	}
	if _, hasStop := bundle["Stop"]; hasStop {
		t.Fatal("Stop must not be installed by #388")
	}
	if strings.Contains(command, "decision brief") {
		t.Fatal("decision brief must not be installed by #388")
	}
	timeout := hook["timeout"]
	if timeout != float64(2) && timeout != json.Number("2") && timeout != 2 {
		// decode via encoding/json.Unmarshal uses float64
		if n, ok := timeout.(float64); !ok || n != 2 {
			t.Fatalf("timeout = %#v, want 2", timeout)
		}
	}

	body, err := os.ReadFile(settings)
	if err != nil || string(body) != string(originalSettings) {
		t.Fatalf("settings.json changed: %s %v", body, err)
	}
}

func TestAgyWriteIsIdempotentAndKeepsSiblingNamedHooks(t *testing.T) {
	home := t.TempDir()
	path := agyHooksPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	existing := []byte(`{
  "orca-status": {
    "Stop": [
      {
        "type": "command",
        "command": "echo orca",
        "timeout": 10
      }
    ]
  }
}
`)
	if err := os.WriteFile(path, existing, 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Run(agyRequest(home, true))
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Text)
	}
	root := readAgyHooks(t, path)
	if _, ok := root["orca-status"].(map[string]any); !ok {
		t.Fatalf("sibling named hook wiped: %#v", root)
	}
	bundle := root["sdf-agy"].(map[string]any)
	if len(bundle["SessionStart"].([]any)) != 1 {
		t.Fatalf("expected one SessionStart handler: %#v", bundle["SessionStart"])
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Run(agyRequest(home, true))
	if err != nil || again.Wrote {
		t.Fatal(err, again.Text)
	}
	if !strings.Contains(again.Text, "already has these values") {
		t.Fatal(again.Text)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("second write changed hooks.json\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if len(readAgyHooks(t, path)["sdf-agy"].(map[string]any)["SessionStart"].([]any)) != 1 {
		t.Fatal("duplicate SessionStart handlers")
	}
}

func TestAgyAliasesResolveToSameInit(t *testing.T) {
	home := t.TempDir()
	ep := Endpoint{Host: "127.0.0.1", HTTPPort: 4318, GRPCPort: 4317}
	for _, agent := range []string{"agy", "antigravity", "antigravity-cli"} {
		res, err := Run(Request{Agent: agent, Home: home, ProjectDir: home, Write: false, Endpoint: ep})
		if err != nil {
			t.Fatalf("%s: %v", agent, err)
		}
		if !strings.Contains(res.Text, "sdf-agy") || !strings.Contains(res.Text, `tool\":\"agy\"`) {
			t.Fatalf("%s output missing agy bundle:\n%s", agent, res.Text)
		}
	}
}

func TestAgyCheckReportsHooksAndWarnings(t *testing.T) {
	home := t.TempDir()
	req := agyRequest(home, false)
	text, err := Configured(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, agyHooksPath(home)) || !strings.Contains(text, "false") {
		t.Fatalf("unconfigured check:\n%s", text)
	}
	if !strings.Contains(text, "trusted") || !strings.Contains(text, "Restart") {
		t.Fatalf("check should warn about trusted workspaces and restart:\n%s", text)
	}

	if _, err := Run(agyRequest(home, true)); err != nil {
		t.Fatal(err)
	}
	text, err = Configured(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "true") || !strings.Contains(text, "sdf-agy") {
		t.Fatalf("configured check:\n%s", text)
	}
}
