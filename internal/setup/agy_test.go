package setup

import (
	"encoding/json"
	"os"
	"os/exec"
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
		"Stop",
		"conversationId",
		`tool\":\"agy\"`,
		"decision brief",
		"injectSteps",
		"hook stop",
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
	for _, want := range []string{"wrote ", "trusted", "Restart", "decision brief", "injectSteps", "skill"} {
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
	if !ok || len(handlers) != 2 {
		t.Fatalf("SessionStart %#v", bundle["SessionStart"])
	}
	open, brief := agySessionStartPair(t, handlers)
	command, _ := open["command"].(string)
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
	briefCmd, _ := brief["command"].(string)
	if briefCmd != agyDecisionBriefCommand {
		t.Fatalf("brief command:\n%s", briefCmd)
	}
	if !strings.Contains(briefCmd, "injectSteps") || !strings.Contains(briefCmd, "systemMessage") {
		t.Fatalf("brief should wrap injectSteps systemMessage:\n%s", briefCmd)
	}
	stops, ok := bundle["Stop"].([]any)
	if !ok || len(stops) != 1 {
		t.Fatalf("Stop %#v", bundle["Stop"])
	}
	stop, ok := stops[0].(map[string]any)
	if !ok {
		t.Fatal(stops[0])
	}
	stopCmd, _ := stop["command"].(string)
	if stopCmd != stopHookCommand("agy") {
		t.Fatalf("stop command:\n%s", stopCmd)
	}
	for _, hook := range []map[string]any{open, brief, stop} {
		assertAgyTimeout(t, hook["timeout"], 2)
	}
	if _, hasPost := bundle["PostToolUse"]; hasPost {
		t.Fatal("PostToolUse must not be installed")
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "hooks.json")); !os.IsNotExist(err) {
		t.Fatal("project .agents/hooks.json must not be written")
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
	if len(bundle["SessionStart"].([]any)) != 2 {
		t.Fatalf("expected open + brief SessionStart handlers: %#v", bundle["SessionStart"])
	}
	if len(bundle["Stop"].([]any)) != 1 {
		t.Fatalf("expected one Stop handler: %#v", bundle["Stop"])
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
	againRoot := readAgyHooks(t, path)
	againBundle := againRoot["sdf-agy"].(map[string]any)
	if len(againBundle["SessionStart"].([]any)) != 2 {
		t.Fatal("duplicate SessionStart handlers")
	}
	if len(againBundle["Stop"].([]any)) != 1 {
		t.Fatal("duplicate Stop handlers")
	}
}

func TestAgyKeepsUserTunedTimeouts(t *testing.T) {
	home := t.TempDir()
	path := agyHooksPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	existing := map[string]any{
		"sdf-agy": map[string]any{
			"SessionStart": []any{
				map[string]any{
					"type":    "command",
					"command": agySessionOpenCommand("http://127.0.0.1:4318/v1/sessions"),
					"timeout": 9,
				},
				map[string]any{
					"type":    "command",
					"command": agyDecisionBriefCommand,
					"timeout": 7,
				},
			},
			"Stop": []any{
				map[string]any{
					"type":    "command",
					"command": stopHookCommand("agy"),
					"timeout": 11,
				},
			},
		},
	}
	body, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(body, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Run(agyRequest(home, true))
	if err != nil || res.Wrote {
		t.Fatal(err, res.Wrote, res.Text)
	}
	root := readAgyHooks(t, path)
	bundle := root["sdf-agy"].(map[string]any)
	open, brief := agySessionStartPair(t, bundle["SessionStart"].([]any))
	assertAgyTimeout(t, open["timeout"], 9)
	assertAgyTimeout(t, brief["timeout"], 7)
	stop := bundle["Stop"].([]any)[0].(map[string]any)
	assertAgyTimeout(t, stop["timeout"], 11)
}

func agySessionStartPair(t *testing.T, handlers []any) (open, brief map[string]any) {
	t.Helper()
	for _, h := range handlers {
		hook, ok := h.(map[string]any)
		if !ok {
			t.Fatalf("handler %#v", h)
		}
		switch {
		case isAgySessionOpenHook(hook):
			if open != nil {
				t.Fatalf("duplicate open handler: %#v", handlers)
			}
			open = hook
		case isAgyDecisionBriefHook(hook):
			if brief != nil {
				t.Fatalf("duplicate brief handler: %#v", handlers)
			}
			brief = hook
		default:
			t.Fatalf("unexpected SessionStart handler: %#v", hook)
		}
	}
	if open == nil || brief == nil {
		t.Fatalf("open/brief missing: open=%v brief=%v handlers=%#v", open != nil, brief != nil, handlers)
	}
	return open, brief
}

func assertAgyTimeout(t *testing.T, got any, want int) {
	t.Helper()
	switch n := got.(type) {
	case float64:
		if int(n) != want {
			t.Fatalf("timeout = %#v, want %d", got, want)
		}
	case json.Number:
		i, err := n.Int64()
		if err != nil || int(i) != want {
			t.Fatalf("timeout = %#v, want %d", got, want)
		}
	case int:
		if n != want {
			t.Fatalf("timeout = %#v, want %d", got, want)
		}
	default:
		t.Fatalf("timeout = %#v, want %d", got, want)
	}
}

func TestAgyUpgradesPlainBriefToInjectSteps(t *testing.T) {
	home := t.TempDir()
	path := agyHooksPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	existing := map[string]any{
		"sdf-agy": map[string]any{
			"SessionStart": []any{
				map[string]any{
					"type":    "command",
					"command": agySessionOpenCommand("http://127.0.0.1:4318/v1/sessions"),
					"timeout": 2,
				},
				map[string]any{
					"type":    "command",
					"command": decisionBriefCommand,
					"timeout": 2,
				},
			},
			"Stop": []any{
				map[string]any{
					"type":    "command",
					"command": stopHookCommand("agy"),
					"timeout": 2,
				},
			},
		},
	}
	body, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(body, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Run(agyRequest(home, true))
	if err != nil || !res.Wrote {
		t.Fatal(err, res.Wrote, res.Text)
	}
	root := readAgyHooks(t, path)
	bundle := root["sdf-agy"].(map[string]any)
	_, brief := agySessionStartPair(t, bundle["SessionStart"].([]any))
	if brief["command"] != agyDecisionBriefCommand {
		t.Fatalf("plain brief not upgraded:\n%v", brief["command"])
	}
}

func TestAgyDecisionBriefCommandEmitsInjectSteps(t *testing.T) {
	dir := t.TempDir()
	sdfBin := filepath.Join(dir, "sdf")
	script := "#!/bin/sh\nprintf '%s' " + shQuote("constraint\tkeep-local\tuser\tDo not \"push\".\n") + "\n"
	if err := os.WriteFile(sdfBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", agyDecisionBriefCommand)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("command failed: %v out=%q", err, out)
	}
	var got struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("stdout not injectSteps JSON: %v\n%s", err, out)
	}
	if len(got.InjectSteps) != 1 {
		t.Fatalf("injectSteps: %#v", got.InjectSteps)
	}
	want := "constraint\tkeep-local\tuser\tDo not \"push\"."
	if got.InjectSteps[0].SystemMessage.SystemMessage != want {
		t.Fatalf("systemMessage=%q want %q", got.InjectSteps[0].SystemMessage.SystemMessage, want)
	}

	empty := exec.Command("sh", "-c", agyDecisionBriefCommand)
	empty.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(sdfBin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err = empty.Output()
	if err != nil || len(out) != 0 {
		t.Fatalf("empty brief should print nothing: err=%v out=%q", err, out)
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
