package setup

import (
	"strings"
	"testing"
)

func TestSessionHookCurlDisablesProxyAndGitWgetLimitsRedirects(t *testing.T) {
	session := sessionHookCommand("claude-code", "open", "http://127.0.0.1:4318/v1/sessions")
	if !strings.Contains(session, "--noproxy '*'") {
		t.Fatalf("session hook: %s", session)
	}
	grok := grokSessionHookCommand("open", "http://127.0.0.1:4318/v1/sessions")
	if !strings.Contains(grok, "--noproxy '*'") {
		t.Fatalf("grok hook: %s", grok)
	}
	if strings.Count(hookScriptTemplate, "--max-redirect=0") != 2 {
		t.Fatalf("wget redirects:\n%s", hookScriptTemplate)
	}
	pi := piExtension("http://127.0.0.1:4318/v1/sessions")
	if !strings.Contains(pi, `redirect: "error"`) {
		t.Fatalf("pi fetch:\n%s", pi)
	}
}
