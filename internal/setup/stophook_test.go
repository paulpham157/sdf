package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitStopHookIsIdempotentAndKeepsSessionEdges(t *testing.T) {
	home := t.TempDir()
	ep := Endpoint{Host: "127.0.0.1", HTTPPort: 4318}

	claude := filepath.Join(home, ".claude", "settings.json")
	if _, err := Run(Request{Agent: "claude-code", Home: home, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	before := readStopFile(t, claude)
	assertOneStop(t, before, "claude-code", "Stop")
	if !strings.Contains(before, "SessionStart") || !strings.Contains(before, "SessionEnd") || !strings.Contains(before, "/v1/sessions") {
		t.Fatalf("session edges missing:\n%s", before)
	}
	if _, err := Run(Request{Agent: "claude-code", Home: home, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	if after := readStopFile(t, claude); after != before {
		t.Fatalf("claude settings changed on the second init")
	}

	codexHome := filepath.Join(home, "codex")
	codex := filepath.Join(codexHome, "hooks.json")
	if _, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	before = readStopFile(t, codex)
	assertOneStop(t, before, "codex", "Stop")
	if !strings.Contains(before, "SessionStart") || !strings.Contains(before, "SessionEnd") || !strings.Contains(before, "thread_id") {
		t.Fatalf("codex session edges missing:\n%s", before)
	}
	if _, err := Run(Request{Agent: "codex", Home: home, CodexHome: codexHome, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	if after := readStopFile(t, codex); after != before {
		t.Fatalf("codex hooks.json changed on the second init")
	}

	t.Setenv("GROK_HOME", filepath.Join(home, "grok-home"))
	grok := filepath.Join(home, "grok-home", "hooks", "sdf-session.json")
	if _, err := Run(Request{Agent: "grok", Home: home, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	before = readStopFile(t, grok)
	assertOneStop(t, before, "grok", "Stop")
	if !strings.Contains(before, "SessionStart") || !strings.Contains(before, "SessionEnd") || !strings.Contains(before, "GROK_SESSION_ID") {
		t.Fatalf("grok session edges missing:\n%s", before)
	}
	if _, err := Run(Request{Agent: "grok", Home: home, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	if after := readStopFile(t, grok); after != before {
		t.Fatalf("grok hooks changed on the second init")
	}

	project := t.TempDir()
	pi := filepath.Join(project, ".pi", "extensions", "sdf-session.js")
	if _, err := Run(Request{Agent: "pi", Home: home, ProjectDir: project, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	before = readStopFile(t, pi)
	if strings.Count(before, "agent_before_settle") != 1 || !strings.Contains(before, `sdf hook stop --agent pi`) || !strings.Contains(before, "session_start") || !strings.Contains(before, "session_shutdown") {
		t.Fatalf("pi extension:\n%s", before)
	}
	if _, err := Run(Request{Agent: "pi", Home: home, ProjectDir: project, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	if after := readStopFile(t, pi); after != before {
		t.Fatalf("pi extension changed on the second init")
	}

	t.Setenv("QWEN_HOME", "")
	if _, err := Run(Request{Agent: "qwen", Home: home, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	qwen := filepath.Join(home, ".qwen", "settings.json")
	before = readStopFile(t, qwen)
	assertOneStop(t, before, "qwen", "Stop")
	if !strings.Contains(before, `"telemetry"`) || !strings.Contains(before, `"enabled": true`) {
		t.Fatalf("qwen telemetry missing:\n%s", before)
	}
	if _, err := Run(Request{Agent: "qwen", Home: home, Write: true, Endpoint: ep}); err != nil {
		t.Fatal(err)
	}
	if after := readStopFile(t, qwen); after != before {
		t.Fatalf("qwen settings changed on the second init")
	}
}

func TestRemovedAgentsAreNotInitialized(t *testing.T) {
	ep := Endpoint{Host: "127.0.0.1", HTTPPort: 4318}
	for _, name := range []string{"gemini", "copilot", "opencode", "agy"} {
		home := t.TempDir()
		_, err := Run(Request{Agent: name, Home: home, Write: true, Endpoint: ep})
		want, _ := RemovedSupportError(name)
		if err == nil || err.Error() != want {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func assertOneStop(t *testing.T, body, agent, event string) {
	t.Helper()
	needle := "sdf hook stop --agent " + agent
	if strings.Count(body, needle) != 1 {
		t.Fatalf("%s stop command count %d\n%s", agent, strings.Count(body, needle), body)
	}
	if !strings.Contains(body, `"`+event+`"`) {
		t.Fatalf("%s event %s missing\n%s", agent, event, body)
	}
}

func readStopFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(bytes.TrimSpace(b))
}
