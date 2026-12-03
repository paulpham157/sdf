package setup

import (
	"fmt"
	"path/filepath"
	"strings"
)

const agyBundleName = "sdf-agy"

// agyTimeout is the default SessionStart/Stop handler budget in seconds for
// agy (hooks.json timeouts are seconds; Claude-style agents use the same 2s).
const agyTimeout = 2

func agy(req Request) (Result, error) {
	path := filepath.Join(req.Home, ".gemini", "config", "hooks.json")
	settings := filepath.Join(req.Home, ".gemini", "settings.json")
	url := req.Endpoint.base() + "/v1/sessions"
	var b strings.Builder
	fmt.Fprintf(&b, "Antigravity CLI (agy) has no native OTLP exporter. sdf installs SessionStart hooks that post a session open and inject a decision brief, plus a Stop hook that runs sdf hook stop.\n")
	fmt.Fprintf(&b, "Hooks go in %s under the named bundle %s.\n", path, agyBundleName)
	fmt.Fprintf(&b, "%s is not modified; that file is for Gemini CLI.\n", settings)
	b.WriteString(agyDecisionBriefNote())
	b.WriteString(agyTrustRestartNote())
	b.WriteString("\n")

	merge := func(root map[string]any) (bool, error) {
		return mergeAgyHooks(root, url)
	}
	var status string
	var err error
	if req.Write {
		status, err = mergeJSON(path, true, merge)
		if err != nil {
			return Result{}, err
		}
	} else {
		status = previewJSON(path, merge, map[string]any{agyBundleName: true})
	}
	b.WriteString(status)
	b.WriteString(hookTokenNoteFor(req.Endpoint))
	return Result{Text: b.String(), Wrote: strings.HasPrefix(status, "wrote ")}, nil
}

// agyDecisionBriefNote explains the SessionStart brief install. Live #391
// (agy 1.5.23 print mode) showed plain SessionStart stdout is not injected;
// injectSteps with a nested systemMessage is (public hooks schema).
func agyDecisionBriefNote() string {
	return "SessionStart also runs a fail-open decision brief wrapped as injectSteps (systemMessage). If that inject is missing or sdf is not on PATH, use the sdf decision skill.\n"
}

func agyTrustRestartNote() string {
	return "If agy skips customizations for an untrusted workspace, add the workspace to trustedWorkspaces in ~/.gemini/antigravity-cli/settings.json (sdf does not edit that list).\n" +
		"Restart agy after init so it reloads hooks.\n"
}

func agyConfigured(req Request) string {
	path := filepath.Join(req.Home, ".gemini", "config", "hooks.json")
	want := req.Endpoint.base()
	hit := false
	if root, err := readJSON(path); err == nil {
		if bundle, ok := root[agyBundleName].(map[string]any); ok {
			if handlers, ok := bundle["SessionStart"].([]any); ok {
				for _, h := range handlers {
					hook, _ := h.(map[string]any)
					cmd, _ := hook["command"].(string)
					if isAgySessionOpenHook(hook) && strings.Contains(cmd, want) {
						hit = true
						break
					}
				}
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "agy %s has %s SessionStart pointing at %s: %t\n", path, agyBundleName, want, hit)
	b.WriteString(agyTrustRestartNote())
	return b.String()
}

// mergeAgyHooks installs or updates the named sdf-agy bundle's SessionStart
// open + decision-brief handlers and Stop reminder without touching sibling
// named hooks or Gemini settings.json.
func mergeAgyHooks(root map[string]any, url string) (bool, error) {
	raw, present := root[agyBundleName]
	bundle, ok := raw.(map[string]any)
	if present && !ok {
		return false, fmt.Errorf("%s is not an object (%s); it was not changed", agyBundleName, jsonKind(raw))
	}
	if bundle == nil {
		bundle = map[string]any{}
		root[agyBundleName] = bundle
	}
	changed := false

	raw, present = bundle["SessionStart"]
	handlers, ok := raw.([]any)
	if present && !ok {
		return false, fmt.Errorf("%s.SessionStart is not an array (%s); it was not changed", agyBundleName, jsonKind(raw))
	}
	merged, openChanged := mergeAgyFlatHook(handlers, isAgySessionOpenHook, agySessionOpenCommand(url), agyTimeout)
	merged, briefChanged := mergeAgyFlatHook(merged, isAgyDecisionBriefHook, agyDecisionBriefCommand, agyTimeout)
	if openChanged || briefChanged {
		bundle["SessionStart"] = merged
		changed = true
	}

	raw, present = bundle["Stop"]
	stops, ok := raw.([]any)
	if present && !ok {
		return false, fmt.Errorf("%s.Stop is not an array (%s); it was not changed", agyBundleName, jsonKind(raw))
	}
	stopMerged, stopChanged := mergeAgyFlatHook(stops, isSdfStopHook, stopHookCommand("agy"), agyTimeout)
	if stopChanged {
		bundle["Stop"] = stopMerged
		changed = true
	}
	return changed, nil
}

// mergeAgyFlatHook updates or appends one sdf command handler in an agy-style
// flat event array (no Claude-style matcher groups). match selects the sdf
// handler; further matches are dropped. A user-tuned positive timeout is kept.
func mergeAgyFlatHook(handlers []any, match func(map[string]any) bool, command string, timeout int) ([]any, bool) {
	found, changed := false, false
	out := make([]any, 0, len(handlers)+1)
	for _, h := range handlers {
		hook, ok := h.(map[string]any)
		if !ok || !match(hook) {
			out = append(out, h)
			continue
		}
		if found {
			changed = true
			continue
		}
		found = true
		if hook["command"] != command {
			hook["command"] = command
			changed = true
		}
		if t, _ := hook["type"].(string); t != "command" {
			hook["type"] = "command"
			changed = true
		}
		if !positiveHookTimeout(hook["timeout"]) {
			hook["timeout"] = timeout
			changed = true
		}
		out = append(out, hook)
	}
	if !found {
		out = append(out, map[string]any{
			"type":    "command",
			"command": command,
			"timeout": timeout,
		})
		changed = true
	}
	return out, changed
}

// agySessionOpenCommand posts a session open. Session id comes from agy's
// stdin field conversationId (camelCase). Fail-open like the other agents.
func agySessionOpenCommand(url string) string {
	body := `{"tool":"agy","session_id":"%s","edge":"open","reason":"%s"}`
	return fmt.Sprintf(`export PATH="$PATH:/usr/bin:/bin"; json=$(cat); `+
		`sid=$(printf '%%s' "$json" | %s); [ -n "$sid" ] || exit 0; `+
		`reason=$(printf '%%s' "$json" | %s); `+
		`[ -n "$reason" ] || reason=$(printf '%%s' "$json" | %s); `+
		`payload=$(printf '%s' "$sid" "$reason"); %s`+
		`printf '%%s\n' "$sdf_auth" | curl -sf -m 1 -X POST -H 'content-type: application/json' -H @- `+
		`--data "$payload" %s >/dev/null 2>&1 || true`,
		fieldExpr("conversationId"), fieldExpr("source"), fieldExpr("reason"),
		body, hookTokenShFor(url), shQuote(url))
}

func isAgySessionOpenHook(hook map[string]any) bool {
	if t, ok := hook["type"].(string); ok && t != "command" {
		return false
	}
	command, _ := hook["command"].(string)
	rest, ok := strings.CutPrefix(command, agySessionOpenHead())
	if !ok {
		return false
	}
	for _, post := range sdfHookPosts {
		if url, ok := strings.CutPrefix(rest, post); ok {
			if url, ok := strings.CutSuffix(url, sdfHookEnd); ok && sdfHookURL(url) {
				return true
			}
		}
	}
	return false
}

func agySessionOpenHead() string {
	const url = "http://127.0.0.1:1/v1/sessions"
	command := agySessionOpenCommand(url)
	const payloadEnd = `"$sid" "$reason"); `
	i := strings.Index(command, payloadEnd)
	if i < 0 {
		return "\x00"
	}
	return command[:i+len(payloadEnd)]
}

// agyDecisionBriefCommand is the SessionStart brief for agy. Live #391 locked
// that plain brief stdout is not injected; SessionStart must emit injectSteps
// with a nested systemMessage object (public hooks schema / #391 probe).
// Fail-open: missing sdf, empty brief, awk failure, or non-zero status prints
// nothing and exits 0. awk escapes \, ", tab, CR, and newlines for the JSON
// string; other brief bytes (including UTF-8) pass through.
const agyDecisionBriefCommand = `command -v sdf >/dev/null 2>&1 || exit 0; sdf_out=$(sdf decision brief </dev/null 2>/dev/null) || exit 0; [ -n "$sdf_out" ] || exit 0; sdf_esc=$(printf '%s' "$sdf_out" | awk 'BEGIN{ORS=""} {s=$0; gsub(/\\/,"\\\\",s); gsub(/"/,"\\\"",s); gsub(/\t/,"\\t",s); gsub(/\r/,"\\r",s); if(NR>1) printf "\\n"; printf "%s",s}') || exit 0; printf '{"injectSteps":[{"systemMessage":{"systemMessage":"%s"}}]}\n' "$sdf_esc"; exit 0`

// isAgyDecisionBriefHook recognizes the current injectSteps brief command and
// older plain decisionBriefCommand forms so re-init upgrades them in place.
func isAgyDecisionBriefHook(hook map[string]any) bool {
	if isSdfDecisionBriefHook(hook) {
		return true
	}
	if t, _ := hook["type"].(string); t != "command" {
		return false
	}
	command, _ := hook["command"].(string)
	return command == agyDecisionBriefCommand
}
