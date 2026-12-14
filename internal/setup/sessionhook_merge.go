package setup

import (
	"encoding/json"
	"fmt"
	neturl "net/url"
	"os"
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
)

// mergeSessionHooks adds sdf's session hook to each event array under
// root["hooks"] without touching the user's own entries. commands maps an
// event name (SessionStart, SessionEnd) to the command sdf wants there.
//
// An existing sdf hook, including one written by an older sdf with another
// host, port, or command text, is updated in place, so its group, matcher,
// and position stay where they are. Further sdf copies of the same event are
// removed, and a group left with no hooks by that removal is dropped. When the
// event has no sdf hook, one matcher-less group is appended after the user's
// groups. A second run with the same commands changes nothing.
func mergeSessionHooks(root map[string]any, tool string, commands map[string]string) (bool, error) {
	raw, present := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if present && !ok {
		return false, fmt.Errorf("hooks is not an object (%s); it was not changed", jsonKind(raw))
	}
	if hooks == nil {
		hooks = map[string]any{}
		root["hooks"] = hooks
	}
	events := make([]string, 0, len(commands))
	for event := range commands {
		events = append(events, event)
	}
	sort.Strings(events)
	changed := false
	for _, event := range events {
		raw, present := hooks[event]
		groups, ok := raw.([]any)
		if present && !ok {
			return false, fmt.Errorf("hooks.%s is not an array (%s); it was not changed", event, jsonKind(raw))
		}
		merged, eventChanged := mergeEventHooks(groups, tool, commands[event])
		if eventChanged {
			hooks[event] = merged
			changed = true
		}
	}
	return changed, nil
}

func mergeEventHooks(groups []any, tool, command string) ([]any, bool) {
	found, changed := false, false
	out := make([]any, 0, len(groups)+1)
	for _, g := range groups {
		group, ok := g.(map[string]any)
		list, listOK := group["hooks"].([]any)
		if !ok || !listOK {
			out = append(out, g)
			continue
		}
		kept := make([]any, 0, len(list))
		for _, h := range list {
			hook, ok := h.(map[string]any)
			if !ok || !isSdfSessionHook(hook, tool) {
				kept = append(kept, h)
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
			kept = append(kept, hook)
		}
		if len(kept) == 0 && len(list) > 0 {
			continue
		}
		if len(kept) != len(list) {
			group["hooks"] = kept
		}
		out = append(out, group)
	}
	if !found {
		out = append(out, hookGroup(command))
		changed = true
	}
	return out, changed
}

// mergeInitHooks is the Claude and Codex init merge: session-edge hooks, then
// the SessionStart decision-brief hook, then the Stop hook. Each command is
// recognized on its own, so a brief command is never treated as an edge hook.
// An earlier Claude Code SDF_TASK SessionStart hook is removed. Codex never
// installed that hook.
func mergeInitHooks(root map[string]any, tool string, commands map[string]string) (bool, error) {
	edge, err := mergeSessionHooks(root, tool, commands)
	if err != nil {
		return false, err
	}
	brief, err := mergeDecisionBriefHooks(root, decisionBriefCommandFor(tool))
	if err != nil {
		return false, err
	}
	var dropped bool
	if tool == "claude-code" {
		dropped, err = dropTaskHooks(root)
		if err != nil {
			return false, err
		}
	}
	stop, err := mergeStopHook(root, "Stop", stopHookCommand(tool), stopHookTimeout, "", "")
	if err != nil {
		return false, err
	}
	return edge || brief || dropped || stop, nil
}

// mergeStopHook adds sdf's decision-reminder command to one hook event
// (Claude, Codex, and Qwen Stop) without touching the user's own entries or
// the session-edge hooks. An existing sdf stop command is updated in place.
// A user-tuned positive timeout is kept. A second run with the same command
// changes nothing. matcher and name are set only on a group this call appends.
func mergeStopHook(root map[string]any, event, command string, timeout int, matcher, name string) (bool, error) {
	raw, present := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if present && !ok {
		return false, fmt.Errorf("hooks is not an object (%s); it was not changed", jsonKind(raw))
	}
	if hooks == nil {
		hooks = map[string]any{}
		root["hooks"] = hooks
	}
	raw, present = hooks[event]
	groups, ok := raw.([]any)
	if present && !ok {
		return false, fmt.Errorf("hooks.%s is not an array (%s); it was not changed", event, jsonKind(raw))
	}
	merged, changed := mergeStopEventHooks(groups, command, timeout, matcher, name)
	if changed {
		hooks[event] = merged
	}
	return changed, nil
}

func mergeStopEventHooks(groups []any, command string, timeout int, matcher, name string) ([]any, bool) {
	found, changed := false, false
	out := make([]any, 0, len(groups)+1)
	for _, g := range groups {
		group, ok := g.(map[string]any)
		list, listOK := group["hooks"].([]any)
		if !ok || !listOK {
			out = append(out, g)
			continue
		}
		kept := make([]any, 0, len(list))
		for _, h := range list {
			hook, ok := h.(map[string]any)
			if !ok || !isSdfStopHook(hook) {
				kept = append(kept, h)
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
			if !positiveHookTimeout(hook["timeout"]) {
				hook["timeout"] = timeout
				changed = true
			}
			kept = append(kept, hook)
		}
		if len(kept) == 0 && len(list) > 0 {
			continue
		}
		if len(kept) != len(list) {
			group["hooks"] = kept
		}
		out = append(out, group)
	}
	if !found {
		hook := map[string]any{"type": "command", "command": command, "timeout": timeout}
		if name != "" {
			hook["name"] = name
		}
		group := map[string]any{"hooks": []any{hook}}
		if matcher != "" {
			group["matcher"] = matcher
		}
		out = append(out, group)
		changed = true
	}
	return out, changed
}

func isSdfStopHook(hook map[string]any) bool {
	if t, _ := hook["type"].(string); t != "command" {
		return false
	}
	command, _ := hook["command"].(string)
	command = strings.TrimPrefix(command, claudeGuard)
	for _, agent := range []string{"claude-code", "codex", "qwen", "grok", "pi", "cursor"} {
		if command == strings.TrimPrefix(stopHookCommand(agent), claudeGuard) {
			return true
		}
	}
	return false
}

// mergeDecisionBriefHooks adds sdf's decision-brief command to hooks.SessionStart
// without touching the user's own entries or the session-edge hook. An existing
// sdf brief hook, including an earlier command form or a missing timeout, is
// updated in place. A user-tuned positive timeout is kept; the default
// timeout is added only when it is missing or not a positive number.
// Further sdf copies are removed, and a group left empty by that removal is
// dropped. When SessionStart has no brief hook, one matcher-less group is
// appended. A second run with the same command and a positive timeout
// changes nothing.
func mergeDecisionBriefHooks(root map[string]any, command string) (bool, error) {
	return mergeMatchedSessionStart(root, command, isSdfDecisionBriefHook)
}

// dropTaskHooks removes Claude Code's SDF_TASK SessionStart command. A user's
// hook that mentions SDF_TASK, or wraps the old command, is left in place.
// A group left empty by the removal is dropped. A second run changes nothing.
func dropTaskHooks(root map[string]any) (bool, error) {
	raw, present := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if present && !ok {
		return false, fmt.Errorf("hooks is not an object (%s); it was not changed", jsonKind(raw))
	}
	if hooks == nil {
		return false, nil
	}
	raw, present = hooks["SessionStart"]
	groups, ok := raw.([]any)
	if present && !ok {
		return false, fmt.Errorf("hooks.SessionStart is not an array (%s); it was not changed", jsonKind(raw))
	}
	if !present {
		return false, nil
	}
	merged, changed := dropMatchedEventHooks(groups, isSdfTaskHook)
	if !changed {
		return false, nil
	}
	if len(merged) == 0 {
		delete(hooks, "SessionStart")
	} else {
		hooks["SessionStart"] = merged
	}
	return true, nil
}

func dropMatchedEventHooks(groups []any, match func(map[string]any) bool) ([]any, bool) {
	changed := false
	out := make([]any, 0, len(groups))
	for _, g := range groups {
		group, ok := g.(map[string]any)
		list, listOK := group["hooks"].([]any)
		if !ok || !listOK {
			out = append(out, g)
			continue
		}
		kept := make([]any, 0, len(list))
		for _, h := range list {
			hook, ok := h.(map[string]any)
			if ok && match(hook) {
				changed = true
				continue
			}
			kept = append(kept, h)
		}
		if len(kept) == 0 && len(list) > 0 {
			changed = true
			continue
		}
		if len(kept) != len(list) {
			group["hooks"] = kept
		}
		out = append(out, group)
	}
	return out, changed
}

func mergeMatchedSessionStart(root map[string]any, command string, match func(map[string]any) bool) (bool, error) {
	raw, present := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if present && !ok {
		return false, fmt.Errorf("hooks is not an object (%s); it was not changed", jsonKind(raw))
	}
	if hooks == nil {
		hooks = map[string]any{}
		root["hooks"] = hooks
	}
	raw, present = hooks["SessionStart"]
	groups, ok := raw.([]any)
	if present && !ok {
		return false, fmt.Errorf("hooks.SessionStart is not an array (%s); it was not changed", jsonKind(raw))
	}
	merged, changed := mergeMatchedEventHooks(groups, command, match)
	if changed {
		hooks["SessionStart"] = merged
	}
	return changed, nil
}

func mergeMatchedEventHooks(groups []any, command string, match func(map[string]any) bool) ([]any, bool) {
	found, changed := false, false
	out := make([]any, 0, len(groups)+1)
	for _, g := range groups {
		group, ok := g.(map[string]any)
		list, listOK := group["hooks"].([]any)
		if !ok || !listOK {
			out = append(out, g)
			continue
		}
		kept := make([]any, 0, len(list))
		for _, h := range list {
			hook, ok := h.(map[string]any)
			if !ok || !match(hook) {
				kept = append(kept, h)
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
			if !positiveHookTimeout(hook["timeout"]) {
				hook["timeout"] = decisionBriefTimeout
				changed = true
			}
			kept = append(kept, hook)
		}
		if len(kept) == 0 && len(list) > 0 {
			continue
		}
		if len(kept) != len(list) {
			group["hooks"] = kept
		}
		out = append(out, group)
	}
	if !found {
		out = append(out, decisionBriefGroup(command))
		changed = true
	}
	return out, changed
}

// jsonKind names a decoded JSON value's type for an error message.
func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	default:
		return "a number"
	}
}

// isSdfSessionHook recognizes a command hook sdf wrote for tool. Only the
// exact command text an sdf build has generated matches: the current
// sessionHookCommand, or one of the earlier forms in sdfHookPosts, for either
// edge, with any receiver URL (an earlier init may have used another host or
// port). sdf has no separate marker in the hook, so the whole command is the
// marker. A user's hook that merely curls /v1/sessions, or names the tool in
// a payload, or wraps sdf's command in more shell, is never matched, so it is
// never rewritten or removed. testdata/sdf_session_hooks.tsv holds every form
// sdf has written; a test checks each one still matches.
func isSdfSessionHook(hook map[string]any, tool string) bool {
	if t, _ := hook["type"].(string); t != "command" {
		return false
	}
	command, _ := hook["command"].(string)
	if tool == "claude-code" {
		command = strings.TrimPrefix(command, claudeGuard)
	}
	for _, edge := range []string{"open", "close"} {
		rest, ok := strings.CutPrefix(command, sdfHookHead(tool, edge))
		if !ok {
			continue
		}
		for _, post := range sdfHookPosts {
			if url, ok := strings.CutPrefix(rest, post); ok {
				for _, end := range sdfHookEnds {
					if url, ok := strings.CutSuffix(url, end); ok && sdfHookURL(url) {
						return true
					}
				}
			}
		}
	}
	return false
}

// isSdfDecisionBriefHook recognizes a command hook sdf wrote to run
// `sdf decision brief` at SessionStart. Only the exact command text an sdf
// build has generated matches, with or without the Claude Grok guard.
// testdata/sdf_decision_brief_hooks.tsv holds every form; a test checks each
// one still matches. A user's hook that merely runs `sdf decision brief`, or
// wraps sdf's command in more shell, is never matched.
func isSdfDecisionBriefHook(hook map[string]any) bool {
	if t, _ := hook["type"].(string); t != "command" {
		return false
	}
	command, _ := hook["command"].(string)
	command = strings.TrimPrefix(command, claudeGuard)
	for _, form := range sdfDecisionBriefCommands {
		if command == form {
			return true
		}
	}
	return false
}

// sdfDecisionBriefCommands is every command text sdf has written for the
// decision-brief SessionStart hook, without the Claude Grok guard. The guard
// is stripped before comparison. Newest first.
var sdfDecisionBriefCommands = []string{
	decisionBriefCommand,   // current, capture in sdf_out
	decisionBriefCommandV2, // unreleased, exec
	decisionBriefCommandV1, // unreleased, no capture, || exit 0
}

// isSdfTaskHook recognizes Claude Code's SDF_TASK SessionStart command.
// Only the exact text in sdfTaskCommands matches, with or without the Grok
// guard. A user's hook that mentions SDF_TASK, or wraps this command, is
// not matched. The decision-brief commands are not in this list, so re-init
// still upgrades those on their own recognizer.
func isSdfTaskHook(hook map[string]any) bool {
	if t, _ := hook["type"].(string); t != "command" {
		return false
	}
	command, _ := hook["command"].(string)
	command = strings.TrimPrefix(command, claudeGuard)
	for _, form := range sdfTaskCommands {
		if command == form {
			return true
		}
	}
	return false
}

// sdfTaskCommands is every SDF_TASK hook body sdf has written, without the
// Claude Grok guard. Newest first. Init removes a matching hook. It does
// not install a new one. Keep a replaced body here so an older install
// is still recognized and removed.
var sdfTaskCommands = []string{
	taskEnvCommand,
	taskEnvCommandV1, // unreleased; basename stripped a trailing newline
}

// positiveHookTimeout reports whether v is a positive integer timeout, as
// written by sdf or tuned by the user. decodeSettings uses UseNumber, so a
// value read back from a file is a json.Number.
func positiveHookTimeout(v any) bool {
	switch n := v.(type) {
	case int:
		return n > 0
	case int64:
		return n > 0
	case float64:
		return n > 0 && n == float64(int64(n))
	case json.Number:
		i, err := n.Int64()
		return err == nil && i > 0
	default:
		return false
	}
}

// sdfHookHead is the start of sdf's hook command for tool and edge, through
// the payload assignment. It has not changed since the first hook sdf wrote,
// apart from the Codex thread guard, which every Codex form has had.
func sdfHookHead(tool, edge string) string {
	const url = "http://127.0.0.1:1/v1/sessions"
	command := sessionHookCommand(tool, edge, url)
	if tool == "codex" {
		event := "SessionStart"
		if edge == "close" {
			event = "SessionEnd"
		}
		command = codexHookCommands(url)[event]
	}
	const payloadEnd = `"$sid" "$reason"); `
	i := strings.Index(command, payloadEnd)
	if i < 0 {
		return "\x00"
	}
	return command[:i+len(payloadEnd)]
}

// sdfHookPost is the post sdf hooks made since the receiver token (#206)
// and before curl was told not to use a proxy.
const sdfHookPost = `printf '%s\n' "$sdf_auth" | curl -sf -m 1 -X POST -H 'content-type: application/json' -H @- --data "$payload" `

// sdfHookPostNoProxy is sdfHookPost with curl --noproxy '*', so a session
// hook does not send the payload through an ambient proxy.
const sdfHookPostNoProxy = `printf '%s\n' "$sdf_auth" | curl -sf -m 1 --noproxy '*' -X POST -H 'content-type: application/json' -H @- --data "$payload" `

// sdfHookEmitPost is the current post: sdf hook emit reads the token
// itself, so the command line carries only the URL.
const sdfHookEmitPost = `command -v sdf >/dev/null 2>&1 || exit 0; printf '%s' "$payload" | sdf hook emit session --url `

// sdfHookPosts is the text between the payload assignment and the URL, in
// every form sdf has written, newest first. The curl and wget-era strings
// stay so a later sdf init replaces them in place.
var sdfHookPosts = []string{
	sdfHookEmitPost,                    // current, sdf hook emit
	hookTokenSh + sdfHookPostNoProxy,   // loopback receiver, curl --noproxy
	`sdf_auth=; ` + sdfHookPostNoProxy, // other receiver, curl --noproxy
	hookTokenSh + sdfHookPost,          // loopback receiver, #206
	`sdf_auth=; ` + sdfHookPost,        // other receiver, since #206
	`sdf_tok=$(printf '%s' "${SDF_OTLP_TOKEN:-}" | tr -d '[:space:]'); if [ -z "$sdf_tok" ] && [ -n "${SDF_OTLP_TOKEN_FILE:-}" ]; then sdf_tok=$(tr -d '[:space:]' < "${SDF_OTLP_TOKEN_FILE:-}" 2>/dev/null); fi; sdf_auth=; [ -z "$sdf_tok" ] || sdf_auth="Authorization: Bearer $sdf_tok"; ` + sdfHookPost, // loopback, #206
	`curl -sf -m 1 -X POST -H 'content-type: application/json' --data "$payload" `, // #203
	`curl -sf -m 2 -X POST -H 'content-type: application/json' --data "$payload" `, // the first hook
}

// sdfHookEnds is how an sdf hook finishes the post. The current command
// discards stdout only, so a both-set token warning still reaches the
// agent. The older form discarded stderr too.
var sdfHookEnds = []string{
	` >/dev/null || true`,
	` >/dev/null 2>&1 || true`,
}

// sdfHookURL accepts the URL argument of an sdf hook: an http URL to
// /v1/sessions, single-quoted as shQuote writes it, or bare as the first
// hook wrote it.
func sdfHookURL(arg string) bool {
	if inner, ok := strings.CutPrefix(arg, "'"); ok {
		inner, ok = strings.CutSuffix(inner, "'")
		if !ok || strings.Contains(inner, "'") {
			return false
		}
		arg = inner
	} else if strings.ContainsAny(arg, " \t\n'\"\\$;&|<>()`*?[]{}~#") {
		return false
	}
	u, err := neturl.Parse(arg)
	return err == nil && u.Scheme == "http" && u.Host != "" && u.User == nil &&
		u.Path == "/v1/sessions" && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery
}

// codexHookCheck runs the hooks.json merge plan without writing, and returns
// the error codexHookFile would hit: a file that is not JSON, or a hooks
// value it refuses. A missing file is fine; codexHookFile creates it.
func codexHookCheck(path, url string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	_, _, err := planJSON(path, func(root map[string]any) (bool, error) {
		return mergeInitHooks(root, "codex", codexHookCommands(url))
	})
	return err
}

// codexHookFile writes a new hooks.json, or merges sdf's hooks into an
// existing one so the user's own hooks and other keys stay.
func codexHookFile(run *backup.Run, path, url string) (string, error) {
	var (
		status string
		err    error
	)
	if _, err = os.Stat(path); os.IsNotExist(err) {
		status, err = writeBytes(run, path, []byte(codexHooks(url)), true)
	} else {
		status, err = mergeJSON(run, path, true, func(root map[string]any) (bool, error) {
			return mergeInitHooks(root, "codex", codexHookCommands(url))
		})
	}
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(status, "wrote ") {
		status += codexHooksTrustNote
	}
	return status, nil
}

// codexHookPreview is the dry-run line for the hooks.json merge --write
// does after the [otel] table (or instead of it, when the table is already
// there): what it would change, or why it would refuse.
func codexHookPreview(path, url string) string {
	_, changed, err := planJSON(path, func(root map[string]any) (bool, error) {
		return mergeInitHooks(root, "codex", codexHookCommands(url))
	})
	switch {
	case err != nil:
		return fmt.Sprintf("hooks: --write will not change %s: %v\n", path, err)
	case !changed:
		return "hooks: " + path + " already has sdf's SessionStart and SessionEnd hooks, the decision brief hook, and the Stop hook\n"
	default:
		return "hooks: --write also merges sdf's SessionStart and SessionEnd hooks into " + path +
			" (including the decision brief SessionStart hook and the Stop hook; your own hooks there are kept; " + backupNote + ")\n" +
			codexHooksTrustNote
	}
}

// codexHooksTrustNote tells the user to trust new or changed hooks in Codex's
// /hooks UI. Codex skips them until they are trusted; trust is tied to the
// hook hash, so an upgrade that changes the command needs a fresh trust.
const codexHooksTrustNote = "Review and trust the new or changed sdf hooks in Codex's /hooks after this init, and again after any later upgrade that changes a hook. Codex skips new or changed hooks until they are trusted; trust is tied to the hook hash.\n"

// decisionBriefStoreNote is appended to Claude and Codex init output. Grok
// uses grokBriefNote. The hook and sdf serve share one default,
// ~/.sdf/data/sdf-telemetry.sqlite. SDF_DB or --db selects another file.
// serve.json's db is that default when it is set. A file in the working
// directory is not adopted. sdf init does not record a path: the hooks are
// user-global, so baking in --db at init time would point every session at
// whatever directory init happened to run in.
func decisionBriefStoreNote() string {
	return "The decision brief hook reads the same store as sdf serve and the other sdf decision commands. The default is ~/.sdf/data/sdf-telemetry.sqlite. SDF_DB or --db selects another file. When ~/.sdf/config/serve.json sets db, that path is the default. Point the daemon at that same store, or the hook injects nothing.\n"
}
