package setup

import (
	"strings"
	"testing"
)

func TestInstalledHooksPostThroughHookEmit(t *testing.T) {
	session := sessionHookCommand("claude-code", "open", "http://127.0.0.1:4318/v1/sessions")
	grok := grokSessionHookCommand("open", "http://127.0.0.1:4318/v1/sessions")
	pi := piExtension("http://127.0.0.1:4318/v1/sessions")
	for name, text := range map[string]string{
		"session": session,
		"grok":    grok,
		"pi":      pi,
		"git":     hookScriptTemplate,
	} {
		if strings.Contains(text, "curl") || strings.Contains(text, "wget") || strings.Contains(text, "fetch") {
			t.Fatalf("%s still posts with curl, wget, or fetch:\n%s", name, text)
		}
	}
	const emit = "sdf hook emit session --url "
	if !strings.Contains(session, emit) || !strings.Contains(grok, emit) {
		t.Fatalf("session hooks do not call emit\nsession: %s\ngrok: %s", session, grok)
	}
	if !strings.Contains(pi, `spawnSync("sdf", ["hook", "emit", "session", "--url"`) {
		t.Fatalf("pi does not call emit:\n%s", pi)
	}
	if !strings.Contains(hookScriptTemplate, "hook emit git-commit --url") {
		t.Fatalf("git hook does not call emit:\n%s", hookScriptTemplate)
	}
}
