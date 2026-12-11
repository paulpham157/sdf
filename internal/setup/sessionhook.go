package setup

import (
	"fmt"
	"net"
	neturl "net/url"
	"strings"
)

// fieldExpr pulls the string value of one JSON key. The payload is one flat
// object, so a single match is enough and a missing key yields an empty string.
// The match is greedy, so a repeated key returns the last value.
func fieldExpr(name string) string {
	return `sed -n 's/.*"` + name + `"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p'`
}

// firstFieldExpr prints the first string value of one JSON key. fieldExpr is
// greedy and would return a later copy inside toolInput. A key whose opening
// quote is escaped is skipped, so a mention inside an earlier string is not
// the id. The program does not use $0: Grok refuses a hook command whose
// plain $VAR is not assigned.
func firstFieldExpr(name string) string {
	return `awk 'BEGIN { key = "\"` + name + `\""; if ((getline s) < 1) exit 0; i = 1; while (1) { j = index(substr(s, i), key); if (j == 0) exit 0; pos = i + j - 1; if (pos > 1 && substr(s, pos - 1, 1) == "\\") { i = pos + 1; continue } rest = substr(s, pos + length(key)); sub(/^[[:space:]]*:[[:space:]]*/, "", rest); if (substr(rest, 1, 1) != "\"") exit 0; rest = substr(rest, 2); q = index(rest, "\""); if (q < 2) exit 0; printf "%s", substr(rest, 1, q - 1); exit 0 } }'`
}

// hookTokenSh sets sdf_auth to an Authorization header line when a receiver
// token is available to the hook process, and to an empty string otherwise.
// It reads the same variables, the same way, as sdf serve
// (resolveServeOTLPToken): SDF_OTLP_TOKEN, else the file named by
// SDF_OTLP_TOKEN_FILE, with whitespace trimmed from the ends only (blank
// lines and a CR are dropped; spaces inside the token are kept). When both
// variables are set, sdf serve refuses to start, so the hook sends no token
// and says why on stderr. The token is never written into a hook file. The
// header reaches curl on stdin (-H @-), so it is not in curl's argument
// list; an empty line adds no header, so a receiver without a token works
// as before. Every name is sdf_-prefixed and assigned in the command, or
// uses the ${NAME:-} form, so Grok's load-time $VAR substitution leaves it
// alone. sdf_line is read with the shell's read builtin, whose default IFS
// trims leading and trailing blanks.
const hookTokenSh = `sdf_tok=; sdf_line=; sdf_auth=; ` +
	`sdf_tok=$(printf '%s\n' "${SDF_OTLP_TOKEN:-}" | tr -d '\r' | ` + hookTrimSh + `); ` +
	`if [ -n "$sdf_tok" ] && [ -n "${SDF_OTLP_TOKEN_FILE:-}" ]; then ` +
	`echo 'sdf: SDF_OTLP_TOKEN and SDF_OTLP_TOKEN_FILE are both set (sdf serve refuses that too); not sending a token' >&2; sdf_tok=; ` +
	`elif [ -n "${SDF_OTLP_TOKEN_FILE:-}" ]; then ` +
	`sdf_tok=$(tr -d '\r' 2>/dev/null < "${SDF_OTLP_TOKEN_FILE:-}" | ` + hookTrimSh + `); fi; ` +
	`[ -z "$sdf_tok" ] || sdf_auth="Authorization: Bearer $sdf_tok"; `

// hookTrimSh prints the first non-blank line of its input with leading and
// trailing blanks removed, which is strings.TrimSpace for a one-line token.
// A last line without a newline is still read.
const hookTrimSh = `{ while read -r sdf_line && [ -z "$sdf_line" ]; do :; done; printf '%s' "$sdf_line"; }`

// hookTokenShFor is hookTokenSh when u is a loopback receiver, and an empty
// sdf_auth otherwise: the token is only ever sent to localhost, 127.0.0.0/8,
// or ::1, never over plain HTTP to another host. sdf serve refuses a
// non-loopback Host anyway, so nothing that could work is lost.
func hookTokenShFor(u string) string {
	if loopbackURL(u) {
		return hookTokenSh
	}
	return `sdf_auth=; `
}

// loopbackURL reports whether u is an http URL whose host is localhost or a
// loopback IP address.
func loopbackURL(u string) bool {
	parsed, err := neturl.Parse(u)
	if err != nil || parsed.Scheme != "http" {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// jsTokenHeaders is the Pi header builder for a loopback
// receiver. jsPlainHeaders, for any other host, never reads the token.
const jsTokenHeaders = `import { readFileSync } from "node:fs"

// The receiver token, read when the hook posts from SDF_OTLP_TOKEN, else the
// file named by SDF_OTLP_TOKEN_FILE, the same variables sdf serve reads, the same
// way. It is not stored in this file. No token sends no Authorization header.
const sdfHeaders = () => {
  const headers = { "content-type": "application/json" }
  // Trimmed at the ends only, and both variables set is refused, as sdf serve does.
  let token = (process.env.SDF_OTLP_TOKEN || "").trim()
  if (token && process.env.SDF_OTLP_TOKEN_FILE) {
    console.error("sdf: SDF_OTLP_TOKEN and SDF_OTLP_TOKEN_FILE are both set (sdf serve refuses that too); not sending a token")
    return headers
  }
  if (!token && process.env.SDF_OTLP_TOKEN_FILE) {
    try { token = readFileSync(process.env.SDF_OTLP_TOKEN_FILE, "utf8").trim() } catch (e) {}
  }
  if (token && !/[\r\n]/.test(token)) headers.authorization = "Bearer " + token
  return headers
}
`

const jsPlainHeaders = `// The receiver is not on loopback, so the receiver token is never sent.
const sdfHeaders = () => ({ "content-type": "application/json" })
`

func jsHeaders(u string) string {
	if loopbackURL(u) {
		return jsTokenHeaders
	}
	return jsPlainHeaders
}

// sessionHookCommand reads the JSON an agent passes a command hook on stdin and
// posts one session edge to the collector. It exits 0 even when the collector
// is down, so a stopped sdf never blocks the agent. The two events differ only
// in the edge ("open" or "close") in the posted payload, and Codex reuses the
// command with its thread guard inserted (codexHookCommands).
func sessionHookCommand(tool, edge, url string) string {
	body := fmt.Sprintf(`{"tool":%q,"session_id":"%%s","edge":%q,"reason":"%%s"}`, tool, edge)
	return fmt.Sprintf(`export PATH="$PATH:/usr/bin:/bin"; json=$(cat); `+
		`sid=$(printf '%%s' "$json" | %s); [ -n "$sid" ] || exit 0; `+
		`reason=$(printf '%%s' "$json" | %s); `+
		`[ -n "$reason" ] || reason=$(printf '%%s' "$json" | %s); `+
		`payload=$(printf '%s' "$sid" "$reason"); %s`+
		`printf '%%s\n' "$sdf_auth" | curl -sf -m 1 -X POST -H 'content-type: application/json' -H @- `+
		`--data "$payload" %s >/dev/null 2>&1 || true`,
		fieldExpr("session_id"), fieldExpr("source"), fieldExpr("reason"), body, hookTokenShFor(url), shQuote(url))
}

// claudeHooks is the command sdf adds to each event under "hooks" in
// ~/.claude/settings.json (see mergeSessionHooks). Both events carry
// session_id, which is the session.id the exporter sends.
//
// Grok Build also runs the hooks in ~/.claude/settings.json by default
// (grok-build user-guide/10-hooks.md, "Hook Locations") and sets
// GROK_HOOK_EVENT on every hook process (xai-grok-hooks/src/runner/command.rs).
// Without the guard a Grok session would post a claude-code open and close.
// ${GROK_HOOK_EVENT:-} is a modifier form, which Grok leaves for sh.
func claudeHooks(url string) map[string]string {
	return map[string]string{
		"SessionStart": claudeGuard + sessionHookCommand("claude-code", "open", url),
		"SessionEnd":   claudeGuard + sessionHookCommand("claude-code", "close", url),
	}
}

const claudeGuard = `[ -z "${GROK_HOOK_EVENT:-}" ] || exit 0; `

// decisionBriefTimeout is the SessionStart hook timeout in seconds. Claude
// Code defaults command hooks to 600s, which would stall a session if sdf
// hung. The agent kills the hook at this budget; the command also fail-opens.
const decisionBriefTimeout = 2

// stopHookTimeout is the Stop hook budget in seconds for agents that count
// timeout in seconds (Claude Code, Codex, Qwen, Grok). The command itself
// fails open well inside it.
const stopHookTimeout = 2

// decisionBriefCommandV1 is the first unreleased command this branch wrote
// (no capture, with `|| exit 0`). The recognizer still matches it so re-init
// upgrades it in place.
const decisionBriefCommandV1 = `command -v sdf >/dev/null 2>&1 || exit 0; sdf decision brief 2>/dev/null || exit 0`

// decisionBriefCommandV2 is the unreleased exec form. It forwarded sdf's
// exit code, so an old binary or a crash could surface as a SessionStart
// hook error. The recognizer still matches it so re-init upgrades it.
const decisionBriefCommandV2 = `command -v sdf >/dev/null 2>&1 || exit 0; exec sdf decision brief 2>/dev/null`

// decisionBriefCommand is the SessionStart command that prints
// `sdf decision brief` on stdout for the agent to inject. It takes no flags:
// text is the default (a bad flag such as `--json` would exit 2). A missing
// store or no matches prints nothing and exits 0. When the store exists but
// cannot be read or queried, brief prints one stdout line,
// `sdf decision brief unavailable: run sdf decision list`, and still exits 0
// with empty stderr; the hook passes that line through for the agent to
// inject.
//
// Output is captured in sdf_out so a non-zero sdf (an old binary that prints
// usage and exits 2, or a crash) cannot leak text or a non-zero hook status.
// Command substitution also means an orphaned sdf writes to sh's pipe, not
// the agent's stdout. $(...) strips trailing newlines and printf adds one
// back, which matches brief's usual single trailing newline (including a
// 2048-byte cap that ends in \n). `command -v`, `|| exit 0`, and the hook
// timeout are belt-and-braces; brief's own bounds are well under 2s.
const decisionBriefCommand = `command -v sdf >/dev/null 2>&1 || exit 0; sdf_out=$(sdf decision brief </dev/null 2>/dev/null) || exit 0; [ -n "$sdf_out" ] && printf '%s\n' "$sdf_out"; exit 0`

// stopHookCommand is the Stop command sdf installs. It exits 0 when sdf is
// missing or the command fails, and it leaves stdin and stdout alone so the
// agent's payload reaches sdf and the block JSON reaches the agent.
func stopHookCommand(agent string) string {
	cmd := "command -v sdf >/dev/null 2>&1 || exit 0; sdf hook stop --agent " + agent + " || exit 0"
	if agent == "claude-code" {
		return claudeGuard + cmd
	}
	return cmd
}

func decisionBriefCommandFor(tool string) string {
	if tool == "claude-code" {
		return claudeGuard + decisionBriefCommand
	}
	return decisionBriefCommand
}

func hookGroup(command string) map[string]any {
	return map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": command}},
	}
}

func decisionBriefGroup(command string) map[string]any {
	return map[string]any{
		"hooks": []any{map[string]any{
			"type":    "command",
			"command": command,
			"timeout": decisionBriefTimeout,
		}},
	}
}

// codexHooks is ~/.codex/hooks.json. Codex only posts when session_id equals
// the thread id, because a descendant thread reports the shared root id while
// its spans carry the thread id. A descendant never fires SessionEnd, so a
// posted event for one would open a session no span joins.
func codexHooks(url string) string {
	commands := codexHookCommands(url)
	return fmt.Sprintf(`{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": %q}]},
      {"hooks": [{"type": "command", "command": %q, "timeout": %d}]}
    ],
    "SessionEnd": [
      {"hooks": [{"type": "command", "command": %q}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": %q, "timeout": %d}]}
    ]
  }
}
`, commands["SessionStart"], decisionBriefCommand, decisionBriefTimeout, commands["SessionEnd"], stopHookCommand("codex"), stopHookTimeout)
}

// codexHookCommands is the command for each event in hooks.json, used to
// write a new file and to merge into an existing one.
func codexHookCommands(url string) map[string]string {
	guard := `tid=$(printf '%s' "$json" | ` + fieldExpr("thread_id") + `); ` +
		`[ -z "$tid" ] || [ "$tid" = "$sid" ] || exit 0; `
	return map[string]string{
		"SessionStart": insertGuard(sessionHookCommand("codex", "open", url), guard),
		"SessionEnd":   insertGuard(sessionHookCommand("codex", "close", url), guard),
	}
}

// insertGuard places the thread-id check after the session id is read and
// before the post, so a descendant thread exits without posting.
func insertGuard(command, guard string) string {
	const marker = `[ -n "$sid" ] || exit 0; `
	return strings.Replace(command, marker, marker+guard, 1)
}

// grokHooks is $GROK_HOME/hooks/sdf-session.json. Grok's hook JSON matches
// Claude's command-hook shape. The process receives GROK_SESSION_ID, and the
// event JSON uses sessionId rather than session_id. User hooks are trusted;
// a project .grok/hooks file is not, until the folder is trusted.
//
// The decision brief is a PreToolUse hook. A host trial of unified grok
// 2.0.20 on 2026-12-11 showed that SessionStart systemMessage and plain
// stdout never reach the model, and that PreToolUse
// hookSpecificOutput.additionalContext does, beside the tool result, on the
// first tool call. A root systemMessage is shown to the user, not placed
// in the model prompt. additionalContext sits in a reminder cut at 10,000
// characters. The default brief is at most 2048 bytes. A session that never
// calls a tool does not see the brief.
// PostToolUse writes the done marker after that tool finishes. A second
// SessionStart command clears the marker when source is load (resume).
// PostCompact clears it after compact. The SessionStart key stays one entry
// so the open post and the resume clear share it.
func grokHooks(url string) string {
	return fmt.Sprintf(`{
  "hooks": {
    "SessionStart": [
      {"hooks": [
        {"type": "command", "command": %q},
        {"type": "command", "command": %q}
      ]}
    ],
    "SessionEnd": [
      {"hooks": [{"type": "command", "command": %q}]}
    ],
    "PreToolUse": [
      {"hooks": [{"type": "command", "command": %q, "timeout": %d}]}
    ],
    "PostToolUse": [
      {"hooks": [{"type": "command", "command": %q}]}
    ],
    "PostCompact": [
      {"hooks": [{"type": "command", "command": %q}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": %q, "timeout": %d}]}
    ]
  }
}
`, grokSessionHookCommand("open", url), grokBriefForgetCommand(true), grokSessionHookCommand("close", url), grokDecisionBriefCommand(), decisionBriefTimeout, grokBriefSettleCommand(), grokBriefForgetCommand(false), stopHookCommand("grok"), stopHookTimeout)
}

// grokBriefJSONPrefix and grokBriefJSONSuffix wrap the escaped stdout of
// `sdf decision brief`. The harness adds its own reminder; the hook passes
// the brief text through unchanged as additionalContext.
const grokBriefJSONPrefix = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","additionalContext":"`
const grokBriefJSONSuffix = `"}}`

// grokBriefMark creates the done file. A failed write is ignored so the tool
// call still proceeds.
const grokBriefMark = `if [ -n "$sdf_mark" ]; then mkdir -p "$(dirname "$sdf_mark")" 2>/dev/null || true; ( : >> "$sdf_mark" ) 2>/dev/null || true; fi; `

// grokBriefWait creates the pending file. PostToolUse promotes it to the done
// file. A failed write is ignored.
const grokBriefWait = `if [ -n "$sdf_wait" ]; then mkdir -p "$(dirname "$sdf_wait")" 2>/dev/null || true; ( : >> "$sdf_wait" ) 2>/dev/null || true; fi; `

// grokBriefReadID stores stdin in sdf_json and the session id in sdf_sid.
// GROK_SESSION_ID wins. Otherwise the first unescaped sessionId, then the
// first unescaped session_id. A later copy inside toolInput is not the id.
func grokBriefReadID() string {
	return `sdf_json=$(cat); ` +
		`sdf_sid=${GROK_SESSION_ID:-}; ` +
		`[ -n "$sdf_sid" ] || sdf_sid=$(printf '%s' "$sdf_json" | ` + firstFieldExpr("sessionId") + `); ` +
		`[ -n "$sdf_sid" ] || sdf_sid=$(printf '%s' "$sdf_json" | ` + firstFieldExpr("session_id") + `); `
}

// grokBriefPaths sets sdf_mark and sdf_wait from the session id. An empty id
// leaves both empty, so the caller writes nothing. The directory is
// XDG_RUNTIME_DIR when that value is absolute, otherwise TMPDIR, otherwise
// /tmp.
func grokBriefPaths() string {
	return `if [ -n "$sdf_sid" ]; then ` +
		`sdf_base=${XDG_RUNTIME_DIR:-}; ` +
		`case "$sdf_base" in /*) ;; *) sdf_base=${TMPDIR:-/tmp} ;; esac; ` +
		`sdf_sum=$(printf '%s\n' "$sdf_sid" | cksum | cut -d ' ' -f 1); ` +
		`sdf_mark="$sdf_base/sdf-grok-brief-$sdf_sum"; ` +
		`sdf_wait="$sdf_base/sdf-grok-brief-wait-$sdf_sum"; ` +
		`fi; `
}

// grokDecisionBriefCommand prints the stdout of `sdf decision brief` (no
// flags, no database path) as PreToolUse additionalContext. It is fail-open:
// a missing sdf, a missing store, an empty brief, or a command error exits 0
// and prints nothing. The unavailable line is non-empty stdout, so it is
// injected, the same way Claude Code injects it.
//
// The id is GROK_SESSION_ID, then the first unescaped sessionId on the hook
// event, then the first unescaped session_id. A later copy inside toolInput
// is not the id. The open and close hooks still use the last match, because
// those events are flat.
//
// Grok starts the hook process at the git toplevel. Before the brief runs,
// the hook changes to the first cwd on the event, the directory the session
// was started in, and reads the store there. A failed cd exits 0 and writes
// no marker, so a later call can try. An empty cwd keeps the process
// directory.
//
// The marker files live under the temp directory, named from cksum of the
// id, so they are neither in the user's project nor in the sqlite store.
// Brief stdout is captured to a temp file, not a command substitution, so a
// trailing newline is kept. An empty brief is a completed attempt and writes
// the done marker before exit. A non-empty brief is escaped to a second temp
// file before any JSON is printed. A failed escape prints nothing and leaves
// no file, so a later tool call can try. A successful escape writes only the
// pending file. PostToolUse writes the done marker when that pending file
// exists, then removes it. A denied or rejected tool has no PostToolUse, so
// the next tool call prints the brief again. The unavailable line is
// non-empty, so it follows that pending path. Resume (SessionStart source
// load) and PostCompact remove both files. If sdf cannot be started, neither
// file is written. When the env var and the event both omit the id, the
// brief is delivered on every tool call and no file is written, because two
// sessions cannot be told apart. A failed marker write does not fail the
// tool call.
//
// Grok substitutes a plain $VAR when it loads the hook file and refuses a
// command whose $VAR stays unresolved. Names Grok would substitute use
// ${NAME:-}. Local names are sdf_-prefixed and assigned in the command.
// The command is not decisionBriefCommand: that form prints the brief as
// raw stdout, which a Grok SessionStart hook does not deliver, and which
// this PreToolUse hook must wrap.
func grokDecisionBriefCommand() string {
	return `export PATH="${PATH:-}:/usr/bin:/bin"; ` +
		`sdf_sid=; sdf_base=; sdf_sum=; sdf_mark=; sdf_wait=; sdf_cwd=; sdf_file=; sdf_esc=; sdf_json=; sdf_awk=0; ` +
		`command -v sdf >/dev/null 2>&1 || exit 0; ` +
		grokBriefReadID() +
		grokBriefPaths() +
		`if [ -n "$sdf_mark" ] && [ -f "$sdf_mark" ]; then exit 0; fi; ` +
		`sdf_cwd=$(printf '%s' "$sdf_json" | ` + firstFieldExpr("cwd") + `); ` +
		`if [ -n "$sdf_cwd" ]; then cd -- "$sdf_cwd" 2>/dev/null || exit 0; fi; ` +
		`sdf_file=$(mktemp 2>/dev/null) || exit 0; ` +
		`if ! sdf decision brief </dev/null >"$sdf_file" 2>/dev/null; then rm -f "$sdf_file" || true; exit 0; fi; ` +
		`if [ ! -s "$sdf_file" ]; then ` + grokBriefMark + `rm -f "$sdf_file" || true; exit 0; fi; ` +
		`sdf_esc=$(mktemp 2>/dev/null) || { rm -f "$sdf_file" || true; exit 0; }; ` +
		`if ! LC_ALL=C awk 'BEGIN { ORS=""; for (i = 1; i < 256; i++) sdf_ord[sprintf("%c", i)] = i; RS = sprintf("%c", 28); if ((getline sdf_line) < 1) exit 1; n = length(sdf_line); for (i = 1; i <= n; i++) { c = substr(sdf_line, i, 1); o = sdf_ord[c]; if (c == "\\") printf "\\\\"; else if (c == "\"") printf "\\\""; else if (c == "\n") printf "\\n"; else if (c == "\r") printf "\\r"; else if (c == "\t") printf "\\t"; else if (o < 32) printf "\\u%04x", o; else printf "%s", c } }' "$sdf_file" >"$sdf_esc"; then rm -f "$sdf_file" "$sdf_esc" || true; exit 0; fi; ` +
		`rm -f "$sdf_file" || true; ` +
		`printf '%s' ` + shQuote(grokBriefJSONPrefix) + `; ` +
		`cat "$sdf_esc" || sdf_awk=1; ` +
		`printf '%s\n' ` + shQuote(grokBriefJSONSuffix) + `; ` +
		`rm -f "$sdf_esc" || true; ` +
		`[ "$sdf_awk" -eq 0 ] || exit 0; ` +
		grokBriefWait +
		`exit 0`
}

// grokBriefSettleCommand promotes a pending brief to the done marker after
// the tool has finished. A missing pending file writes nothing, so a tool
// that ran without a printed brief is not marked. A denied or rejected tool
// has no PostToolUse, and the pending file stays for the next PreToolUse.
// The done marker is written first; the pending file is removed only after
// that write is visible. It does not need sdf on PATH.
func grokBriefSettleCommand() string {
	return `export PATH="${PATH:-}:/usr/bin:/bin"; ` +
		`sdf_sid=; sdf_base=; sdf_sum=; sdf_mark=; sdf_wait=; sdf_json=; ` +
		grokBriefReadID() +
		grokBriefPaths() +
		`if [ -n "$sdf_wait" ] && [ -f "$sdf_wait" ]; then ` +
		grokBriefMark +
		`if [ -f "$sdf_mark" ]; then rm -f "$sdf_wait" || true; fi; ` +
		`fi; ` +
		`exit 0`
}

// grokBriefForgetCommand removes the done marker and the pending file so the
// next tool call can deliver the brief again. onlyLoad limits that to a
// SessionStart whose source is load (resume). PostCompact passes false and
// always clears. Source new, including /new and /clear, leaves the files for
// the id this event names. An empty id removes nothing. It does not need sdf
// on PATH. rm is skipped when the path is empty, because rm -f "" is unsafe.
func grokBriefForgetCommand(onlyLoad bool) string {
	cmd := `export PATH="${PATH:-}:/usr/bin:/bin"; ` +
		`sdf_sid=; sdf_base=; sdf_sum=; sdf_mark=; sdf_wait=; sdf_json=; sdf_source=; ` +
		grokBriefReadID() +
		grokBriefPaths()
	if onlyLoad {
		cmd += `sdf_source=$(printf '%s' "$sdf_json" | ` + firstFieldExpr("source") + `); ` +
			`[ "$sdf_source" = "load" ] || exit 0; `
	}
	cmd += `if [ -n "$sdf_mark" ]; then rm -f "$sdf_mark" "$sdf_wait" || true; fi; exit 0`
	return cmd
}

// grokSessionHookCommand posts one edge. GROK_SESSION_ID is the id Grok puts
// in the hook environment (grok-build 2bdd1d6, xai-grok-hooks
// src/runner/command.rs). sessionId, and its snake_case alias session_id, is
// the same value in the JSON on stdin (src/event.rs, HookEventEnvelope,
// SNAKE_CASE_ALIASES).
//
// Grok substitutes $VAR in a hook command at load time from its own
// environment and refuses a command whose plain $VAR stays unresolved unless
// the command assigns it (docs/custom-hooks.md, "Variable Substitution";
// src/runner/command.rs find_unresolved_env_vars). The local names are
// sdf_-prefixed so a variable in Grok's environment cannot replace them, and
// PATH and GROK_SESSION_ID use the ${NAME:-} modifier form, which Grok leaves
// for sh. A SessionEnd that carries subagentType is a child session closing,
// not the session the exporter reports, so it posts nothing.
//
// The hook also sends the working directory as cwd. It reads workspaceRoot,
// which Grok sets to the git toplevel of the session directory, or that
// directory when it is not in a checkout (xai-grok-shell
// session/acp_session_impl/spawn.rs: find_git_root_from_path(session_info.cwd),
// else session_info.cwd; session/acp_session/hooks.rs make_hook_envelope).
// When workspaceRoot is missing it falls back to cwd, the session directory.
// The value is copied as the escaped JSON string body it already is, so a
// quote or backslash in the path stays escaped and cannot end the payload
// string; the server decodes it.
func grokSessionHookCommand(edge, url string) string {
	body := fmt.Sprintf(`{"tool":"grok","session_id":"%%s","edge":%q,"reason":"%%s","cwd":"%%s"}`, edge)
	return fmt.Sprintf(`export PATH="${PATH:-}:/usr/bin:/bin"; sdf_json=$(cat); `+
		`case "$sdf_json" in *'"subagentType"'*) exit 0 ;; esac; `+
		`sdf_sid=${GROK_SESSION_ID:-}; `+
		`[ -n "$sdf_sid" ] || sdf_sid=$(printf '%%s' "$sdf_json" | %s); `+
		`[ -n "$sdf_sid" ] || sdf_sid=$(printf '%%s' "$sdf_json" | %s); [ -n "$sdf_sid" ] || exit 0; `+
		`sdf_reason=$(printf '%%s' "$sdf_json" | %s); `+
		`[ -n "$sdf_reason" ] || sdf_reason=$(printf '%%s' "$sdf_json" | %s); `+
		`sdf_cwd=$(printf '%%s' "$sdf_json" | %s); `+
		`[ -n "$sdf_cwd" ] || sdf_cwd=$(printf '%%s' "$sdf_json" | %s); `+
		`sdf_payload=$(printf '%s' "$sdf_sid" "$sdf_reason" "$sdf_cwd"); %s`+
		`printf '%%s\n' "$sdf_auth" | curl -sf -m 1 -X POST -H 'content-type: application/json' -H @- `+
		`--data "$sdf_payload" %s >/dev/null 2>&1 || true`,
		fieldExpr("sessionId"), fieldExpr("session_id"), fieldExpr("source"), fieldExpr("reason"),
		jsonStringExpr("workspaceRoot"), jsonStringExpr("cwd"), body, hookTokenShFor(url), shQuote(url))
}

// jsonStringExpr prints the body of one JSON string value with its escapes
// left in place. ([^"\\]|\\.)* cannot stop at an escaped quote, and an
// escaped key inside another value ("x\"workspaceRoot\":...") does not match,
// because the name is followed by a backslash there, not a quote.
func jsonStringExpr(name string) string {
	return `sed -n -E 's/.*"` + name + `"[[:space:]]*:[[:space:]]*"(([^"\\]|\\.)*)".*/\1/p'`
}

// piExtension reads the real session id. pi-otel derives pi.session.id from the
// session file name, which is the timestamp plus the id, so the collector would
// not join it to the spans. session_shutdown also fires when a session is
// replaced rather than ended, and those are not a close.
func piExtension(url string) string {
	return fmt.Sprintf(`// Reports a session opening and closing to the local sdf collector.
%s
import { spawnSync } from "node:child_process"

export default function sdfSession(pi) {
  // Pi awaits the handler (ExtensionRunner.emit). A bare fetch returns
  // before the POST finishes, and pi --print exits with no sdf.session.open.
  // One second matches the curl -m 1 on the other session hooks: a hung
  // collector cannot hold the process, and the abort settles the promise.
  const post = (edge, reason) => {
    let id = ""
    try { id = pi.sessionManager.getSessionId() } catch (e) { return }
    if (!id) return
    const ctrl = new AbortController()
    const timer = setTimeout(() => ctrl.abort(), 1000)
    return fetch(%q, {
      method: "POST",
      headers: sdfHeaders(),
      body: JSON.stringify({ tool: "pi", session_id: id, edge, reason: reason || "" }),
      signal: ctrl.signal,
    }).then((res) => {
      // Headers can arrive while the body sits open. Cancel it so a stalled
      // receiver cannot keep the process alive after the handler returns.
      if (res && res.body && typeof res.body.cancel === "function") return res.body.cancel()
    }).catch(() => {}).finally(() => clearTimeout(timer))
  }
  pi.on("session_start", (event) => post("open", event && event.reason))
  pi.on("session_shutdown", (event) => {
    const reason = event && event.reason
    if (reason === "reload" || reason === "new" || reason === "resume" || reason === "fork") return
    return post("close", reason)
  })
  // One more turn, at most, when this session committed and did not record
  // the decision. spawnSync throws nothing on a missing sdf; a non-zero
  // status or a body that does not ask to continue lets the session settle.
  pi.on("agent_before_settle", (event) => {
    let id = ""
    try { id = pi.sessionManager.getSessionId() } catch (e) { return }
    if (!id) return
    let parsed
    try {
      const res = spawnSync("sh", ["-c", "sdf hook stop --agent pi"], {
        input: JSON.stringify({ session_id: id }),
        encoding: "utf8",
        timeout: 2000,
      })
      if (!res || res.status !== 0 || !res.stdout) return
      parsed = JSON.parse(res.stdout)
    } catch (e) { return }
    if (!parsed || parsed.continue !== true || !Array.isArray(parsed.entries)) return
    // A returned entries list replaces the proposal so far; keep what
    // earlier handlers proposed.
    const prior = event && Array.isArray(event.entries) ? event.entries : []
    return { continue: true, entries: [...prior, ...parsed.entries] }
  })
}
`, jsHeaders(url), url)
}
