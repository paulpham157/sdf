package cli_test

import (
	"strings"
	"testing"
)

func TestInitRemovedAgents(t *testing.T) {
	cases := []struct {
		arg, product string
	}{
		{"copilot", "GitHub Copilot CLI"},
		{"copilot-cli", "GitHub Copilot CLI"},
		{"Copilot", "GitHub Copilot CLI"},
		{"opencode", "OpenCode"},
		{"agy", "Antigravity CLI"},
		{"antigravity", "Antigravity CLI"},
		{"antigravity-cli", "Antigravity CLI"},
		{"AGY", "Antigravity CLI"},
		{"gemini", "Gemini CLI"},
		{"gemini-cli", "Gemini CLI"},
	}
	const supported = "Supported agents: claude-code, codex, pi, qwen, grok."
	for _, c := range cases {
		out := run(t, "init", c.arg)
		want := "sdf init " + c.arg + ": support for " + c.product + " was removed in this release (legacy). " + supported + "\n"
		if out.code != 2 || out.stderr != want || out.stdout != "" {
			t.Fatalf("%s: code %d\nstderr %q\nstdout %q", c.arg, out.code, out.stderr, out.stdout)
		}
		if strings.Contains(out.stderr, "Did you mean") {
			t.Fatalf("%s suggested a replacement:\n%s", c.arg, out.stderr)
		}
	}
}

func TestHookStopRemovedAgents(t *testing.T) {
	out := run(t, "hook", "stop", "--agent", "agy")
	if out.code != 2 || !strings.Contains(out.stderr, "support for Antigravity CLI was removed in this release (legacy)") {
		t.Fatalf("%d %q", out.code, out.stderr)
	}
}
