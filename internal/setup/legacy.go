package setup

import "strings"

// SupportedAgents are the sdf init targets, in the order help lists them.
var SupportedAgents = []string{"claude-code", "codex", "pi", "qwen", "grok"}

// knownAgentsHint is the parenthetical list on unknown-agent errors.
func knownAgentsHint() string {
	return strings.Join(SupportedAgents, ", ")
}

// RemovedAgent reports the product name for an init, store-content, or
// hook-stop name this release no longer accepts. Matching ignores case and
// surrounding space. The names are the ones sdf init used to accept.
func RemovedAgent(name string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "copilot", "copilot-cli":
		return "GitHub Copilot CLI", true
	case "opencode":
		return "OpenCode", true
	case "agy", "antigravity", "antigravity-cli":
		return "Antigravity CLI", true
	case "gemini", "gemini-cli":
		return "Gemini CLI", true
	default:
		return "", false
	}
}

// RemovedSupportError is the sentence appended after the command names the
// flag or argument. Callers prefix it with "sdf init <name>:" or similar.
func RemovedSupportError(name string) (string, bool) {
	label, ok := RemovedAgent(name)
	if !ok {
		return "", false
	}
	return "support for " + label + " was removed in this release (legacy). Supported agents: " + knownAgentsHint() + ".", true
}
