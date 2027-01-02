# Agents

Checked against the docs and the Codex sources below on 2026-11-09. Codex
source citations are from `openai/codex` commit `8703d32`. Pi attribute
names were checked on 2026-11-10 against `pi-otel` 0.3.0 on
`@earendil-works/pi-coding-agent` 1.5.1.

What each tool exports:

| Tool | Traces | Logs | Metrics | Limitation |
| --- | --- | --- | --- | --- |
| Claude Code | Beta spans when `CLAUDE_CODE_ENHANCED_TELEMETRY_BETA=1` and `OTEL_TRACES_EXPORTER=otlp` | Event catalog when `OTEL_LOGS_EXPORTER=otlp` | Counters, including tokens and cost, with `session.id` by default, when `OTEL_METRICS_EXPORTER=otlp` | Nothing is exported until `CLAUDE_CODE_ENABLE_TELEMETRY=1`. Traces also need both trace flags. HTTP is port 4318. gRPC is port 4317 on `sdf-server`; `sdf serve` does not listen for gRPC. |
| Codex CLI | Process spans when `otel.trace_exporter` is an OTLP/HTTP URL | Session record (`codex.sse_event`, `codex.tool_result`, and the other `codex.*` events) | Large catalog. Turn metrics carry `conversation.id` only when every tag is valid | Does not read `OTEL_*`. `metrics_exporter` defaults to `statsig`. A model id containing `:` drops the turn metrics. |
| Qwen Code (`@qwen-code/qwen-code`) | Built in. `qwen-code.interaction`, `qwen-code.llm_request`, `qwen-code.tool` (with `blocked_on_user` and `execution` children), `qwen-code.subagent`, and `qwen-code.hook` spans with `session.id` and `gen_ai.*` | `qwen-code.*` events (`api_response`, `tool_call`, `user_prompt`, ...) with `session.id`. Prompts and request/response text when `logPrompts` is on, which is the default. Every `tool_call` carries the full tool arguments and error text whatever `logPrompts` says. Selective storage keeps the path, one shell command, a failed call's error text, and prompt and response text, and drops the rest | `qwen-code.*` cumulative counters, including `qwen-code.token.usage`. No session id unless `telemetry.metrics.includeSessionId` | Off until `telemetry.enabled`. Default protocol is gRPC on port 4317, which needs `sdf-server`. `sdf serve` does not accept it. No cost metric. A fresh `sdf init qwen` sets `logPrompts: true`. Mapping is from the docs and source (v0.28.4), not a live capture. |
| Grok Build (`grok`) | The external stream has no traces. Internal spans are a separate pipeline, mapped from a signed-in 1.0.92 run (`agent.prompt`, `tool.execution`, ...), when `GROK_INTERNAL_OTLP_TRACES_ENDPOINT` points here and `GROK_INTERNAL_OTLP_HEADERS` replaces the xAI token. One custom-model run with no xAI login sent no traces. Also checked with 2.0.13 (Cursor login): no internal spans arrived. Also checked with 2.0.19 (Cursor login, public grok 1.0.110, 2026-12-11): logs and metrics still arrived, and the log said `Traces stays local under privacy mode 0` even with `GROK_TELEMETRY_ENABLED=session_metrics`, a stand-in `GROK_DEPLOYMENT_KEY`, and `GROK_INTERNAL_OTLP_*` set. The session hook cannot stand in for that span tree. Do not enable trace upload (`[telemetry] trace_upload` / `GROK_TELEMETRY_TRACE_UPLOAD`). That switch is product upload, not local OTLP | `grok_code.*` events (`user_prompt`, `api_request`, `tool_result`, `session_end`, ...) with `session.id`, when `GROK_EXTERNAL_OTEL=1` and `OTEL_LOGS_EXPORTER=otlp`. Grok's defaults leave prompt text and tool bodies off. `sdf init grok` turns the four content gates on | `grok_code.*` delta counters, including `grok_code.token.usage` and `grok_code.cost.usage` (USD), with `session.id` by default. Startup metrics have none. A 2.0.13 Cursor login had no `grok_code.cost.usage` or `cost_usd_micros`, so sdf computes cost | Off until `GROK_EXTERNAL_OTEL=1` and an exporter are both set. HTTP protobuf uses port 4318; gRPC uses port 4317 on `sdf-server`. `sdf serve` does not accept it. No working directory on the events; the session hook from `sdf init grok --write` supplies it, and `--repo` is the fallback. A literal space in the token header always works; 1.0.92 was also seen live to accept `%20`. Mapped from a live 1.0.92 session; `sdf init grok --write`, its session hook (with the working directory), and the git-hook session id were also checked live with 1.0.92. Also checked with 2.0.13 (Cursor login). |
| Pi (`@earendil-works/pi-coding-agent`) plus `pi-otel` | Extension spans (`invoke_agent`, `pi.turn`, `chat`, `execute_tool`) with `session.id` | `pi.session.start` and `pi.session.end` only, and only with `PI_OTEL_LOGS=1`. The id is `pi.session.id` | Counters and one duration histogram, only with `PI_OTEL_METRICS=1`. No session id | Not built in. Metrics and logs default off. Default protocol is gRPC on port 4317, which `sdf-server` accepts. `sdf serve` does not. |

The sections below cover settings, signal catalogs, and how to point each tool at the receiver.

## Decisions at session start

`sdf init --write` still installs the session-edge hooks that post open and
close as `sdf.session` logs to `POST /v1/logs` (see [One-step setup](receiver.md#one-step-setup)).
For Claude Code and Codex it also adds a second SessionStart hook that runs
`sdf decision brief` with no flags. Claude Code and Codex print the brief on
stdout (their SessionStart path takes that text). The Claude/Codex command is
`command -v sdf >/dev/null 2>&1 || exit 0; sdf_out=$(sdf decision brief </dev/null 2>/dev/null) || exit 0; [ -n "$sdf_out" ] && printf '%s\n' "$sdf_out"; exit 0`,
with a 2 second hook timeout. The hook captures stdout so a non-zero `sdf`
(an old binary, a usage error, or a crash) cannot leak text or a non-zero
hook status. The hook is fail-open and never blocks a session. If `sdf` is
not on `PATH`, the store is missing, nothing matched, or the command fails,
the hook exits 0 and injects nothing. When the store exists but cannot be
read, `sdf decision brief` prints
`sdf decision brief unavailable: run sdf decision list` on stdout and exits
0; that is the line Claude Code and Codex inject. If `sdf` is missing, use
the `sdf-decisions` skill. The hook reads the same store as `sdf serve`
and the other `sdf decision` commands. The default is
`~/.sdf/data/sdf-telemetry.sqlite`. `SDF_DB` or `--db` selects another
file. When `~/.sdf/config/serve.json` sets `db`, that path is the default.
A `sdf-telemetry.sqlite` in the session working directory is not used
unless one of those names it. The installed command does
not pass `--db`. Point the daemon at that same store, or the hook injects
nothing. Claude Code's command is prefixed with
`[ -z "${GROK_HOOK_EVENT:-}" ] || exit 0` so a Grok session that also reads
`~/.claude/settings.json` does not inject a Claude brief. `sdf init` keeps
your other hooks; only the exact command text an sdf build has written,
including an earlier unreleased form, is updated in place. A user-tuned
positive hook timeout is kept; the default 2 second timeout is added only
when it is missing or not a positive number.

Grok Build does not use that SessionStart stdout hook. `sdf init grok
--write` adds one `PreToolUse` hook to `$GROK_HOME/hooks/sdf-session.json`
(2 second timeout, fail-open), one `PostToolUse` hook, and one
`PostCompact` hook. On a tool call the PreToolUse hook changes to the
first `cwd` on the event, the directory the session was started in, and
prints the exact stdout of
`sdf decision brief` (no `--db`) as `hookSpecificOutput.additionalContext`.
Grok starts that process at the git toplevel, so the hook changes directory
before it reads `sdf-telemetry.sqlite`. A host trial of unified `grok`
2.0.20 on 2026-12-11 showed that channel reaches the model beside the tool
result, and that a SessionStart `systemMessage` or plain stdout does not.
A session that never calls a tool does not see the brief. The session id is
`GROK_SESSION_ID`, or the first `sessionId` / `session_id` on the hook
event. A non-empty brief writes a pending file outside the project and
outside the sqlite store. PostToolUse writes the done marker only when that
pending file exists, then removes it. A tool denied by another hook, or
rejected at the approval prompt, has no PostToolUse, so the next tool call
delivers the brief again. An empty brief from an existing store writes the
done marker immediately and injects nothing. When the session directory has
no store, the hook injects nothing and writes no marker, so a later tool
call reads a store created there. A missing `sdf` or a command error exits
0 and injects nothing. When the store exists but cannot be read, the
unavailable line still reaches the model. If `sdf` cannot be started,
neither file is written, so a later tool call can try. A missing session id
delivers on every tool call and writes no file. Compact (`PostCompact`)
removes both files, so the next tool call delivers the brief again. Resume
(`SessionStart` source `load`) keeps them, because the restored history
still holds the brief. `/new` and `/clear` are source `new` with a new
id, and the old marker stays. The SessionStart open, SessionEnd
close, and Stop reminder stay. Claude Code's brief command is unchanged,
including its `GROK_HOOK_EVENT` guard, so a Grok session that also reads
`~/.claude/settings.json` does not print a Claude brief on stdout.

Pi, Qwen Code, and Cursor do not get a brief hook. At the start of a
session, run `sdf decision brief` yourself (the same `--db` as `sdf serve`,
default `sdf-telemetry.sqlite` in the working directory), or install the
`sdf-decisions` skill where the agent will load it. `sdf` must be on
`PATH`. That skill requires `scripts/brief` (or `sdf decision brief`) at
session start. Before a push, merge, release, deploy, or architecture
change, that skill requires `scripts/check` (or `sdf decision check`).
The Claude Code and Codex SessionStart hook stays the inline command above;
`sdf init` does not call the skill scripts, so it still works when the
skill folder is not installed. See [Decision brief](outcomes.md#decision-brief)
and [Checking an action](outcomes.md#checking-an-action).

| Agent | Session hook today | Decision brief at session start | Fallback |
| --- | --- | --- | --- |
| Claude Code | `SessionStart` and `SessionEnd` in `~/.claude/settings.json` post open and close | Yes, after `sdf init claude-code --write`: a second SessionStart hook runs `sdf decision brief` (2s timeout, fail-open) | If the hook is not installed, or `sdf` is not on `PATH`, run `sdf decision brief` or use the `sdf-decisions` skill |
| Codex CLI | `SessionStart` and `SessionEnd` in `$CODEX_HOME/hooks.json` post open and close | Yes, after `sdf init codex --write`: a second SessionStart hook runs `sdf decision brief` (2s timeout, fail-open) | If the hook is not installed, or `sdf` is not on `PATH`, run `sdf decision brief` or use the `sdf-decisions` skill |
| Grok Build | `$GROK_HOME/hooks/sdf-session.json` posts open and close (and `cwd`). Grok may also run Claude's `SessionStart` hooks, but sdf's Claude brief hook exits because `GROK_HOOK_EVENT` is set | Yes, after `sdf init grok --write`: the first finished tool call injects `sdf decision brief` through PreToolUse `additionalContext` (2s timeout, fail-open). The brief reads the session directory on the hook event. A denied or rejected first call tries again. Compact delivers it again; resume does not. A session that never calls a tool does not see the brief | If the hook is not installed, the session never calls a tool, or `sdf` is not on `PATH`, run `sdf decision brief` or use the `sdf-decisions` skill |
| Pi | `.pi/extensions/sdf-session.js` (or `~/.pi/agent/extensions` with `--global`) posts open and close | Not injected | The `sdf-decisions` skill, or run `sdf decision brief` |
| Qwen Code | None. The session window is inferred from the records | Not injected | The `sdf-decisions` skill (install path in [skills/README.md](../skills/README.md)), or run `sdf decision brief` |
| Cursor | No `sdf init` target and no session hook to install | Not injected | Run `sdf decision brief` in the session, or install the skill if the agent will load it |

## Decision reminder when a session stops

SessionEnd cannot talk to the model. The Stop hook can. `sdf hook stop --agent AGENT`
reads that event's JSON on stdin and, at most once per session, may refuse the
stop with the reason `Did this session make a decision that is not recorded yet?`. It does
that only when the session has an `sdf.git.commit` and either no stored
decision is linked to the session or no `implements` edge runs from the
session or from one of those commits. A `claude_code.tool_result` commit
does not count. The store is opened read-only (`store.OpenReadOnlyBusy`,
200ms). A missing session id, a missing or unreadable store, a payload that
is not JSON, or a stop the agent already continued (`stop_hook_active`,
Grok's `stopHookActive`, a Grok `reason` other than `end_turn`, or Cursor's
`loop_count` above 0 or a status of `aborted` or `error`) prints nothing and exits 0. The once-per-session
marker is `<db>.stop-reminded`, mode 0600, next to the store file (default
`sdf-telemetry.sqlite` in the working directory). The hook never creates
the store.

`sdf init --write` installs that command for the agents whose config it
already writes. A second run does not add a second copy, and the existing
SessionStart and SessionEnd hooks stay. Cursor has a Stop gate, and
`sdf hook stop` speaks it, but `sdf init` does not write Cursor's hook file
(Cursor is not an `sdf init` agent). The command is below so it can be
installed by hand.

| Agent | Event `sdf init` installs | Block JSON | Session id | Doc checked |
| --- | --- | --- | --- | --- |
| Claude Code | `Stop` in `~/.claude/settings.json`, 2s timeout, guarded so a Grok process that also reads that file exits | `{"decision":"block","reason":"..."}` | payload `session_id`, else `CLAUDE_CODE_SESSION_ID` | [Hooks reference](https://code.claude.com/docs/en/hooks) (Stop decision, `stop_hook_active`; cap 8) |
| Codex CLI | `Stop` in `$CODEX_HOME/hooks.json`, 2s timeout | same `decision`/`reason` (the reason is the next prompt) | `CODEX_THREAD_ID`, else payload `session_id` | [codex-rs Stop input/output](https://github.com/openai/codex/blob/main/codex-rs/hooks/src/schema.rs) (`stop_hook_active`, `decision: block`) |
| Qwen Code | `Stop` in the user `settings.json`, timeout 2 (seconds) | same `decision`/`reason` | payload `session_id`, else `QWEN_CODE_SESSION_ID` | [Qwen Code hooks](https://qwenlm.github.io/qwen-code-docs/en/users/features/hooks/) |
| Grok Build | `Stop` in `$GROK_HOME/hooks/sdf-session.json`, timeout 2 | same `decision`/`reason` | `GROK_SESSION_ID`, else `sessionId` | [Grok hooks](https://grokbook.dev/chapter/10-hooks) (`stopHookActive`, gate only `reason: end_turn`, cap 8) |
| Pi | `agent_before_settle` in the sdf session extension | `{"continue":true,"entries":[{"type":"custom_message",...}]}`, appended after the entries earlier handlers proposed | payload `session_id` (`getSessionId()`), else `PI_SESSION_ID` | [Extensions](https://docs.pi.dev/latest/extensions) |
| Cursor | not installed (no `sdf init` target; hooks are `~/.cursor/hooks.json` or `.cursor/hooks.json`) | `{"followup_message":"..."}` | payload `conversation_id` | [Cursor hooks](https://cursor.com/docs/hooks) (`stop`, `loop_count`, default cap 5) |

Cursor, by hand, in `~/.cursor/hooks.json` (the `stop` value is an array of
command objects, not Claude's matcher groups). Grok also runs the hooks in
that file, so the command exits first when `GROK_HOOK_EVENT` is set, as the
Claude Code hook does; otherwise a Grok stop could spend the session's one
reminder on Cursor's `followup_message`, which Grok does not read:

```json
{
  "version": 1,
  "hooks": {
    "stop": [
      {
        "command": "[ -z \"${GROK_HOOK_EVENT:-}\" ] || exit 0; command -v sdf >/dev/null 2>&1 || exit 0; sdf hook stop --agent cursor || exit 0"
      }
    ]
  }
}
```

The skill is not loaded from this repository. `sdf init <agent> --write`
copies the whole `skills/sdf-decisions` folder (including `scripts/`) into
that agent's personal skill directory. An existing destination is kept.
Without `--write`, init prints the path and creates nothing. The paths are
`~/.claude/skills` (Claude Code), `~/.agents/skills` (Codex),
`~/.qwen/skills` (Qwen Code),
`~/.grok/skills` or `$GROK_HOME/skills` (Grok Build), and
`~/.pi/agent/skills` (Pi). Details are in
[skills/README.md](../skills/README.md).

## Claude Code

Docs: [Monitoring](https://code.claude.com/docs/en/monitoring-usage).

Telemetry is off until `CLAUDE_CODE_ENABLE_TELEMETRY=1`. Metrics, logs, and
traces are separate exporters. Traces are beta. A custom gateway is in
[Claude Code through a gateway](#claude-code-through-a-gateway).

| Signal | Exporter variable | What it carries |
| --- | --- | --- |
| Metrics | `OTEL_METRICS_EXPORTER=otlp` | Counters. Claude Code's default temporality is delta. |
| Logs | `OTEL_LOGS_EXPORTER=otlp` | Events. This is the logs/events protocol, not the metrics protocol. |
| Traces | `OTEL_TRACES_EXPORTER=otlp` plus `CLAUDE_CODE_ENHANCED_TELEMETRY_BETA=1` | Spans. Off unless both are set. |

`service.name` is `claude-code` for terminal sessions and `claude-code-desktop`
for local Desktop Code-tab sessions.

OTLP protocol is `grpc`, `http/protobuf`, or `http/json`. Claude Code has no
default protocol, so set one. HTTP JSON and HTTP protobuf use port 4318,
which `sdf serve` accepts, and send `Content-Type: application/json` or
`application/x-protobuf`. Any other media type is HTTP 415. A request that
carries an `Origin` header is HTTP 403. gRPC uses port 4317 and needs
`sdf-server`; `sdf serve` does not listen for gRPC. `Content-Encoding: gzip`
is inflated, including on a chunked body. The decompressed payload has the
same 8,000,000 byte cap as the raw body. Any other content encoding is
rejected with HTTP 415. gRPC `grpc-encoding: gzip` is accepted on `sdf-server`.

Metrics (unit in parentheses when the docs attach one):

- `claude_code.session.count`
- `claude_code.lines_of_code.count` (`type` `added` or `removed`, plus `model`)
- `claude_code.pull_request.count`
- `claude_code.commit.count`
- `claude_code.cost.usage` (USD)
- `claude_code.token.usage` (tokens; `type` is `input`, `output`, `cacheRead`, or `cacheCreation`)
- `claude_code.code_edit_tool.decision`
- `claude_code.active_time.total` (seconds; `type` `user` or `cli`)

`session.id` is on metrics by default (`OTEL_METRICS_INCLUDE_SESSION_ID=true`).
`model` is on the token, cost, and lines-of-code metrics.

Events the docs list, exported as logs when `OTEL_LOGS_EXPORTER` is set
(attributes always include a short `event.name`, and the log body used by
current builds is the dotted name):

`claude_code.user_prompt`, `assistant_response`, `tool_result`, `api_request`,
`api_error`, `api_refusal`, `api_request_body`, `api_response_body`,
`tool_decision`, `safety_event`, `permission_mode_changed`, `auth`,
`mcp_server_connection`, `internal_error`, `plugin_installed`, `plugin_loaded`,
`skill_activated`, `at_mention`, `api_retries_exhausted`, `hook_registered`,
`hook_execution_start`, `hook_execution_complete`, `hook_plugin_metrics`,
`compaction`, `subagent_completed`, `feedback_survey`, `retention_sweep`,
`managed_settings_resolved`.

`api_request` carries `model`, `cost_usd`, `duration_ms`, `input_tokens`,
`output_tokens`, `cache_read_tokens`, and `cache_creation_tokens`.
`tool_result` carries `tool_name`, `tool_use_id`, `success`, and `duration_ms`.
Prompt text, tool arguments, and tool output stay off the export unless
`OTEL_LOG_USER_PROMPTS`, `OTEL_LOG_TOOL_DETAILS`, or `OTEL_LOG_TOOL_CONTENT`
is `1` (the value in Claude Code's monitoring doc). `sdf init claude-code`
writes the three into `env` in `~/.claude/settings.json`. `--content` is
removed. Selective storage then keeps the prompt, the path, one shell
command, a failed call's tail, and error class and message; see
[content storage](receiver.md#content-storage). Restart `claude` after the
write. A commit SHA inside `tool_parameters` is kept as `sdf.git_commit_id`.

Beta trace spans, when tracing is on:

```text
claude_code.interaction
├── claude_code.llm_request
└── claude_code.tool
    ├── claude_code.tool.blocked_on_user
    └── claude_code.tool.execution
```

[![Claude Code default beta span tree: claude_code.interaction with llm_request and tool children; hook is not in this tree.](diagrams/12-claude-code-spans.png)](diagrams/12-claude-code-spans.png)

Source: [12-claude-code-spans.excalidraw](diagrams/12-claude-code-spans.excalidraw) (open in [Excalidraw](https://excalidraw.com); PNG from `npm run render` under `docs/diagrams`).

`claude_code.hook` is not part of that default hierarchy. It requires detailed
beta tracing (`ENABLE_BETA_TRACING_DETAILED` and `BETA_TRACING_ENDPOINT`),
which also redirects where logs and traces go. Leave that off for this receiver.

`claude_code.llm_request` carries `model`, token counts, and `duration_ms`.
`claude_code.interaction` carries the turn's wall clock. Standard attributes
(`session.id`, `user.id`, `user.email` when signed in, `terminal.type`, and
others) are in the monitoring doc.

## Codex CLI

Config keys: [Configuration reference](https://developers.openai.com/codex/config-reference)
(`otel.exporter`, `otel.trace_exporter`, `otel.metrics_exporter`, and the
`log_user_prompt` / `log_agent_responses` / `log_guardian_assessments` switches).

Crate overview, including which events are opt-in:
[`codex-rs/otel/README.md`](https://github.com/openai/codex/blob/main/codex-rs/otel/README.md).

The config reference documents the exporter keys. It does not list the event
or metric catalog. The names below are the ones the `codex-otel` crate emits
in `openai/codex` at `8703d32` (2026-11-09):

- metrics: [`codex-rs/otel/src/metrics/names.rs`](https://github.com/openai/codex/blob/main/codex-rs/otel/src/metrics/names.rs)
- session logs: [`codex-rs/otel/src/events/session_telemetry.rs`](https://github.com/openai/codex/blob/main/codex-rs/otel/src/events/session_telemetry.rs)

Codex does not use the standard `OTEL_EXPORTER_OTLP_*` environment variables
for its own export. Put an `[otel]` table in the user config
(`$CODEX_HOME/config.toml`, `~/.codex/config.toml` by default). A project-local
`.codex/config.toml` cannot set `otel`; Codex ignores it there. `sdf init codex
--write` also merges a `SessionStart` and `SessionEnd` hook into `hooks.json`,
even when `config.toml` already has an `[otel]` table. `sdf init codex`
sets `log_user_prompt = true` in that table and leaves the other keys.
`--content` is removed. A fresh init writes `log_user_prompt` true.
The hook posts only when the session id equals the thread id, so a descendant
thread reports nothing. Codex skips every sdf hook until it is trusted in
`/hooks`. That includes the session open, the session close, and the decision
brief. `codex exec` silently skips unreviewed hooks, so a run can finish with
no `sdf.session.open` and no error. Read the hook command before trusting it.
In our test, Codex succeeded against a strict Responses gateway with the
flags in [Codex CLI through a gateway](#codex-cli-through-a-gateway).

Each signal has its own exporter, and the defaults are not the same:

| Signal | Config key | Default | OTLP/HTTP endpoint |
| --- | --- | --- | --- |
| Logs | `otel.exporter` | `none` | full URL, including `/v1/logs` |
| Traces | `otel.trace_exporter` | `none` | full URL, including `/v1/traces` |
| Metrics | `otel.metrics_exporter` | `statsig` | full URL, including `/v1/metrics` |

`statsig` sends metrics to Codex's built-in destination, not to this receiver.
Set `metrics_exporter` explicitly or the metrics never arrive here. HTTP
`protocol` is `binary` (protobuf) or `json`. The HTTP setup below is the one
checked against Codex and the one `sdf serve` accepts. gRPC (`otlp-grpc`) on
port 4317 needs `sdf-server`; `sdf serve` does not accept it. Point an
`otlp-grpc` endpoint at `http://127.0.0.1:4317` only when `sdf-server` is
listening.

Resource attributes are `service.name`, `service.version`, and `env` (from
`otel.environment`, default `dev`). What `service.name` is depends on which
Codex process exports. Checked against the Codex 0.167.0 tag
(`rust-v0.167.0`): `codex exec` calls `set_default_originator("codex_exec")`
and passes no service-name override, so it exports `service.name=codex_exec`.
A live `codex exec` on 2026-11-11 exported `codex_exec`. The git-hook event
for that commit used the same name.
`CODEX_INTERNAL_ORIGINATOR_OVERRIDE`, when set, replaces that originator and
therefore the exec service name. The interactive CLI's exporter is the app
server, which passes a service-name override of `codex-app-server`, so the
override does not rename it. The otel crate's examples and loopback test use
`codex-cli`. The CLI's default originator, when nothing overrides it, is
`codex_cli_rs`. Log events also carry `originator` (`codex_cli_rs` for the
CLI, `codex_exec` for `codex exec`), `conversation.id`, `model`,
`app.version`, `auth_mode`, `terminal.type`, and `slug`. `host.name` is
attached on logs only. All of these names classify as tool `codex`.

Logs are the supported session record. Every log from `SessionTelemetry`
includes `conversation.id` and `model`. Event names:

- `codex.conversation_starts`
- `codex.user_prompt` (prompt text is `[REDACTED]` unless `otel.log_user_prompt = true`)
- `codex.api_request` (`duration_ms`, `http.response.status_code`, `attempt`)
- `codex.sse_event` (a `response.completed` event carries `input_token_count`, `output_token_count`, `cached_token_count`, `cache_write_token_count`, `reasoning_token_count`, `tool_token_count`)
- `codex.tool_decision` (`tool_name`, `call_id`, `decision`, `source`)
- `codex.tool_result` (`tool_name`, `call_id`, `duration_ms`, `success`, truncated `arguments` and `output`)
- `codex.sandbox_outcome`
- `codex.websocket_connect`, `codex.websocket_request`, `codex.auth_recovery`
- `codex.turn_cost` (`usage.estimated_usd`)
- `codex.turn_ttft`, `codex.startup_phase`
- `codex.plugin_install_elicitation_sent`, `codex.plugin_install_suggestion`
- `codex.skill_invocation`
- `codex.agent_response` only when `otel.log_agent_responses = true`
- `codex.guardian_assessment` only when `otel.log_guardian_assessments = true`

Traces, when `trace_exporter` is set, are the process's `tracing` spans plus
trace-safe events. There is no documented product span schema comparable to
Claude Code's `claude_code.interaction` tree. Span names are internal. A
completed model response records `gen_ai.usage.input_tokens`,
`gen_ai.usage.output_tokens`, cache token attributes, and
`codex.usage.total_tokens` on the responses span. User prompt text is not
copied onto the trace-safe event.

Metrics are a large in-process catalog. OTLP metrics default to delta
temporality unless `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE` is set.
Names include `codex.turn.e2e_duration_ms`, `codex.turn.token_usage`
(histogram, `token_type` tag in the loopback test), `codex.turn.cost_microusd`
(counter, micro-USD, and this one is tagged with `conversation.id`),
`codex.tool.call`, `codex.tool.call.duration_ms`, `codex.api_request`, and
`codex.websocket.event`. The full list is `names.rs`. Many of those metrics
do not carry `conversation.id`. SDF still stores them. It attaches one to a
session when the datapoint or resource has `session.id` or `conversation.id`,
or when its trace id (or span id) is already on exactly one session, or when
its timestamp falls inside exactly one session of the same tool. Anything
left over is reported as unattributed, not as `session (none)`.

Session metrics are recorded only if every tag passes
`validate_tag_value` in Codex 0.167.0
(`codex-rs/otel/src/metrics/validation.rs` at `rust-v0.167.0`, commit
`086ccc83`). A tag value may contain ASCII letters, digits, `.`, `_`, `-`,
`/`, and `+`. A colon is rejected. `SessionMetricTagValues` puts the wire
`model` on those instruments and does not run it through
`sanitize_metric_tag_value`. There is no config key that keeps the provider
model id for the API call and substitutes a different string on the metric
tag: `model` is that id. An OpenRouter slug such as
`recursive/flint-v1.0:free` therefore drops `codex.turn.token_usage`,
`codex.turn.cost_microusd`, and `codex.turn.e2e_duration_ms`. Codex logs
`metrics histogram [codex.turn.token_usage] failed: tag value contains invalid
characters: ...` instead. A slash-only id such as `openai/gpt-4.1-mini` passes
the check. Process metrics that do not carry the model tag, such as
`codex.process.start`, can still arrive.

`tool_token_count` on `codex.sse_event` / `response.completed` is recorded from
`total_tokens` in `session_telemetry.rs` at the cited commit. The summary
does not add that field on top of the input and output counts.

## Pi

A custom gateway is in [Pi through a gateway](#pi-through-a-gateway).

Pi's own CLI does not export OpenTelemetry. `PI_TELEMETRY` only toggles an
install ping and provider attribution headers. The official
`@earendil-works/pi-telemetry` package is an in-process contract with no
exporter. The package to install is `@earendil-works/pi-coding-agent` (the
older `@mariozechner/pi-coding-agent` name is retired).

Traces, logs, and metrics come from the community extension `pi-otel`, not
from Pi itself. `pi-otel` 0.3.0 defaults to traces on, metrics and logs off,
and gRPC at `http://127.0.0.1:4317`. With `sdf-server` already running, that
default reaches the gRPC port. `sdf serve` does not listen for gRPC. Metrics and logs stay off until you turn them
on with `PI_OTEL_METRICS=1` and `PI_OTEL_LOGS=1`. `PI_OTEL_DISABLED=1` turns
the extension off.

The session id pi-otel exports is the session file's name, which is a
timestamp joined to the id. `sdf init pi --write` installs an extension that
reads the id from the session manager instead and posts the open and the close.
A `session_shutdown` fired because the session was replaced, on `reload`,
`new`, `resume`, or `fork`, is not a close and is not posted. The open and
the close wait for the POST, up to one second, and then continue. A
fire-and-forget request was still in flight when `pi --print` exited, so
`sdf.session.open` never arrived.

The same switches can be set under `otel` in the project file
`.pi/settings.json` or the global file `~/.pi/agent/settings.json` (pi-otel
reads the project file first, environment variables override both; this is
what `sdf init pi --write` and `--write --global` update)
(`protocol`, `signals.traces`, `signals.metrics`, `signals.logs`,
`spanNaming`, `serviceName`). Leave content capture off; the summary does not
need prompts or tool arguments.

With `PI_OTEL_SPAN_NAMING=genai`, `service.name` is `pi` and the span names
are `invoke_agent <agent>`, `pi.turn`, `chat <model>`, and
`execute_tool <tool>`. Spans set `session.id`, `pi.session.id`, and
`gen_ai.conversation.id` to the same id. Logs set only `pi.session.id` (plus
`gen_ai.system=pi`) and are only `pi.session.start` and `pi.session.end`.
Metrics (`gen_ai.client.token.usage`, `gen_ai.client.operation.duration`,
`gen_ai.client.tool.calls`, `gen_ai.client.tool_calls_per_operation`) have no
session id. The summary attaches a Pi metric when its timestamp falls inside
exactly one Pi session; otherwise the metric stays unattributed.

`chat` spans carry `gen_ai.request.model`, `gen_ai.usage.input_tokens`,
`gen_ai.usage.output_tokens`, and `pi.cost.usd`. On the 2026-11-10 capture the
per-turn input and output were additive (975+103+15+152 input and
530+33+99+170 output, matching `gen_ai.client.token.usage` of 1245 and 832).
The summary sums those span counts and does not add the metric again. Cache
and reasoning attributes stay out of that total. `execute_tool` carries
`gen_ai.tool.name`, `gen_ai.tool.call.id`, and `pi.tool.is_error` (false means
the call succeeded).

## Sending to sdf-server

To send agent telemetry to a team `sdf-server`, run the forwarder on your
machine with `sdf start --forward --write-config` and point agents at
`http://127.0.0.1:4318`, as `sdf init` shows. The forwarder redacts each
batch and delivers it with your stored credential. Agents need no token,
so keep per-user `sdf-server` tokens out of exporter headers. The
forwarder accepts OTLP/HTTP only. Setup is in
[Forwarder](receiver.md#forwarder).

## Optional receiver token

When `sdf serve` is started with `--otlp-token` or `SDF_OTLP_TOKEN`, exporters
must send the same value as `Authorization: Bearer <token>`.

For agents that honor the standard OpenTelemetry environment variables
(Claude Code and Pi with pi-otel):

```bash
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer%20$SDF_OTLP_TOKEN"
```

The space after `Bearer` is written as `%20`, as the OpenTelemetry
specification requires for `OTEL_EXPORTER_OTLP_HEADERS`.

For Grok Build a literal space always works, as Grok's own guide writes it:

```bash
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $SDF_OTLP_TOKEN"
```

Grok 1.0.92 was also seen to accept `%20` in a live run on 2026-11-23: with
a receiver token set, its logs and metrics POSTs returned 200. Earlier these
docs said `%20` gets a 401, from the source alone: `parse_header_list` in
grok-build `xai-grok-telemetry/src/external/config.rs` (`2bdd1d6`) splits on
`,` and `=` and trims without percent-decoding. Which build decodes it is
not pinned down, so `sdf init grok` prints the literal space. The internal
span header is the same kind of line (`Authorization=Bearer ${SDF_OTLP_TOKEN:- }`,
space after `:-`). Neither line reads `SDF_OTLP_TOKEN_FILE`. The shell that
launches `grok` has to export `SDF_OTLP_TOKEN` when the receiver requires a
token; the steps are in
[docs/receiver.md](receiver.md#hooks-and-the-token).

Codex does not read `OTEL_*`. Put a `headers` table on each `otlp-http`
exporter instead. Those values are literal; `${SDF_OTLP_TOKEN}` is not
expanded:

```toml
exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/logs", protocol = "binary", headers = { Authorization = "Bearer TOKEN" } } }
trace_exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/traces", protocol = "binary", headers = { Authorization = "Bearer TOKEN" } } }
metrics_exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/metrics", protocol = "binary", headers = { Authorization = "Bearer TOKEN" } } }
```

`sdf init --write` does not add the header or the Codex `headers` field.
The session hooks and the `sdf init --git-hooks` hooks send the token
themselves when `SDF_OTLP_TOKEN` or `SDF_OTLP_TOKEN_FILE` is set where the
agent (or `git`) runs; they read it at run time and never store it. See
[docs/receiver.md](receiver.md#hooks-and-the-token).

## Point Claude Code at it

Set these in the shell that launches `claude`, or in `~/.claude/settings.json`.
A repository `.claude/settings.json` cannot turn these exporters on; Claude
Code ignores the exporter variables there. `sdf init claude-code --write` also
adds a `SessionStart` and `SessionEnd` hook that reports the session boundary.

```bash
export CLAUDE_CODE_ENABLE_TELEMETRY=1
export CLAUDE_CODE_ENHANCED_TELEMETRY_BETA=1
export OTEL_TRACES_EXPORTER=otlp
export OTEL_METRICS_EXPORTER=otlp
export OTEL_LOGS_EXPORTER=otlp
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces
export OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://127.0.0.1:4318/v1/metrics
export OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=http://127.0.0.1:4318/v1/logs
export OTEL_METRIC_EXPORT_INTERVAL=10000
export OTEL_LOGS_EXPORT_INTERVAL=5000
export OTEL_TRACES_EXPORT_INTERVAL=5000
```

If the receiver has a token set, also export
`OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $SDF_OTLP_TOKEN"` with a
literal space, which always works; 1.0.92 also accepted `%20` live (see
[Optional receiver token](#optional-receiver-token)). Grok has no
config-file key for headers.

`sdf init grok` prints those lines and the matching `[telemetry]` table
(`otel_enabled`, `otel_metrics_exporter`, `otel_logs_exporter`,
`otel_protocol`, `otel_endpoint`, the names in the guide's "Config file"
section and in `TelemetryConfig`, `xai-grok-telemetry/src/config.rs`), with
`otel_log_user_prompts`, `otel_log_assistant_responses`,
`otel_log_tool_details`, and `otel_log_tool_content` set to `true`.
Unset, `otel_log_assistant_responses` follows `otel_log_user_prompts`, so
all four are written; an `OTEL_LOG_*` variable in the environment still
wins over the file. `otel_log_tool_details` is a metadata gate,
not a body gate (a 4 KB `tool_parameters` preview, full file paths, verbatim
MCP/skill/plugin names). `sdf init grok` turns it on so file paths arrive.
`sdf init grok --write` appends that table to `$GROK_HOME/config.toml`
(default `~/.grok/config.toml`) when the file has no `[telemetry]` table;
an existing `[telemetry]` table, in any TOML form (`[ telemetry ]`,
inline `telemetry = {...}`, dotted `telemetry.x` keys), gets the four
gates set to `true`, and leaves the other keys and comments. `--content`
is removed.
A `config.toml` that is not valid TOML is refused. A project
`.grok/config.toml` cannot set `otel_*`. Environment variables win over the
file. It also installs `hooks/sdf-session.json` beside it, a session hook
that posts the session's open and close as `sdf.session` logs to `POST /v1/logs`. Grok sets
`GROK_SESSION_ID` on that process; the event JSON field is `sessionId`.
User hooks under `~/.grok/hooks/` are trusted. A project `.grok/hooks/`
file is not, until that folder is trusted. The reasons for the hook
command's shape are in [docs/receiver.md](receiver.md#one-step-setup). With
`sdf init --git-hooks`, a commit Grok makes carries an `SDF-Session`
trailer and links to the session, because Grok puts `GROK_SESSION_ID` in
its shell tool's environment
([docs/receiver.md](receiver.md#git-hooks)). These three were written from
grok-build `2bdd1d6` (read 2026-11-23) and then checked against a live,
signed-in `grok` 1.0.92 in headless mode (`grok -p --always-approve`) on
2026-11-23, with a throwaway repository whose path has a space:

- With only the `config.toml` that `--write` produced (no `OTEL_*` or
  `GROK_EXTERNAL_OTEL` in the environment), logs and metrics arrived with
  `session.id`. That was a signed-in session.
- One later run used a custom model and no xAI login. Exporting produced
  18 logs and 62 metrics, and no traces, once `GROK_EXTERNAL_OTEL=1`,
  `OTEL_LOGS_EXPORTER=otlp`, and `OTEL_METRICS_EXPORTER=otlp` were set in
  the shell.
- The hook posted an open (`source` was `new`) and a close (`reason` was
  `shutdown`) for the same id the telemetry carried, with the repository
  path as `cwd`.
- A commit Grok made from its shell tool with the git hooks installed
  carried `SDF-Session: <session.id>` and linked as `hook`. With the git
  hooks removed, the next session's commit linked as `heuristic` from the
  hook's `cwd`, with no `--repo`.
- Grok ran the `SessionStart` hooks in `~/.claude/settings.json` with
  `GROK_HOOK_EVENT=session_start`, and the sdf Claude Code hook there posted
  nothing.

`OTEL_EXPORTER_OTLP_PROTOCOL=grpc` with
`OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4317` needs `sdf-server`.
`sdf serve` does not listen for gRPC. The signal URLs above are not used
in that mode; gRPC does not append `/v1/traces`.

Metrics and logs do not need `CLAUDE_CODE_ENHANCED_TELEMETRY_BETA`. Traces do.
The metric interval defaults to 60 seconds; the shorter value above is so a
local session shows up while you are still looking. `claude_code.session.count`
is the metric the docs say to look for after a session starts.
`claude_code.user_prompt` is the event to look for after you submit a prompt.

To confirm the receiver saw them:

```bash
sqlite3 sdf-telemetry.sqlite \
  "select name from records where name like 'claude_code.%'"
```

## Point Codex at it

In `$CODEX_HOME/config.toml` (not in a project `.codex/config.toml`):

```toml
[otel]
environment = "dev"
log_user_prompt = false
exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/logs", protocol = "binary" } }
trace_exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/traces", protocol = "binary" } }
metrics_exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/metrics", protocol = "binary" } }
```

Each endpoint is the full signal URL. Codex does not append `/v1/logs` for
you. `protocol = "json"` also works. Header values in this file are literal;
`${ENV_VAR}` is not expanded. If the receiver has a token set, add
`headers = { Authorization = "Bearer TOKEN" }` to each `otlp-http` table,
with the token written out (see [Optional receiver token](#optional-receiver-token)).

Quit Codex so the exporter flushes. Then:

```bash
sqlite3 sdf-telemetry.sqlite \
  "select name, session_id from records where name like 'codex.%'"
```

`session_id` in that table is the first present key among `session.id`,
`conversation.id`, `pi.session.id`, and `gen_ai.conversation.id`, taken from
the datapoint attributes or the resource. Codex uses `conversation.id`.
Claude Code uses `session.id`. Pi logs set only `pi.session.id`.

## Qwen Code

[![Qwen Code span types: qwen-code.interaction with llm_request and tool (blocked_on_user and execution children). subagent and hook are listed as span types; the docs do not specify their parent, so they are drawn as siblings.](diagrams/14-qwen-spans.png)](diagrams/14-qwen-spans.png)

Source: [14-qwen-spans.tldr](diagrams/14-qwen-spans.tldr) (open in [tldraw](https://www.tldraw.com); the official file extension is `.tldr`).

> Mapping below is from QwenLM/qwen-code v0.28.4 (e8424c88, released
> 2026-11-22): [docs/developers/development/telemetry.md](https://github.com/QwenLM/qwen-code/blob/v0.28.4/docs/developers/development/telemetry.md)
> and `packages/core/src/telemetry`. It was not checked against a live
> session. `tests/samples/qwen_*.json` are built from those sources with
> `logPrompts: false`.

A custom gateway is in [Qwen Code through a gateway](#qwen-code-through-a-gateway).

Qwen Code's events, metrics, and spans use `qwen-code.*` and `service.name`
is `qwen-code`. A record that only carries `gemini_cli.*` is not Qwen. It is off
until `telemetry.enabled` is true. `sdf init qwen` writes HTTP on port
4318 (`otlpProtocol: "http"`), which `sdf serve` accepts. That sends
OTLP/JSON and appends `/v1/traces`, `/v1/logs`, and `/v1/metrics` to
`otlpEndpoint`. Qwen's own default is gRPC on port 4317, which needs
`sdf-server`. `sdf serve` does not accept it. `telemetry.outfile` turns
OTLP export off.

```json
{
  "telemetry": {
    "enabled": true,
    "otlpEndpoint": "http://127.0.0.1:4318",
    "otlpProtocol": "http",
    "logPrompts": true
  }
}
```

`logPrompts` defaults to **true**: prompts, API request text (which includes
files Qwen read and its memory extractor's reads of `~/.qwen/memories/`),
and response text go into the logs. A fresh `sdf init qwen` sets it to
`true`, including when the `telemetry` object already exists. `--content`
is removed. `includeSensitiveSpanAttributes`
(default false) copies messages and tool data into spans; `sdf init qwen`
sets it back to false when it finds it on. Those settings decide what Qwen
Code sends; they do not decide what sdf stores. A workspace or system
settings file can turn either back on over what `sdf init qwen` wrote, so
sdf applies selective storage itself before storing anything, whatever the
settings: in logs, `prompt`, `request_text` (which can hold file contents
and `~/.qwen/memories/`), `response_text`, and `function_args`; on spans,
`gen_ai.tool.call.arguments` and `gen_ai.tool.call.result`
(`qwen-code.tool`) and `gen_ai.input.messages`, `gen_ai.output.messages`,
and `gen_ai.system_instructions` (`qwen-code.llm_request`); error text; and
an ERROR span status message. Selective storage keeps prompt and response
text, the path, one shell command, a failed call's tail, and error class
and message; see [content storage](receiver.md#content-storage).

No setting turns off tool arguments: every `qwen-code.tool_call` log carries
the full JSON arguments of the call in `function_args` (the shell command,
the whole content passed to `write_file` or `edit`), and a failed call
carries the tool's error text in `error` and `error.message`
(`logToolCall`, `packages/core/src/telemetry/loggers.ts`, v0.28.4). Its
tool spans repeat the error text. Selective storage keeps the path, one
shell command, and a failed call's error text, and records
`function_args_bytes`, `error_bytes`, and `sdf.redacted` for what it drops.

- Session: logs and spans carry `session.id` (LLM and interaction spans also
  `gen_ai.conversation.id`). The auto-instrumented HTTP `POST` child spans
  have no session id and are attributed through the trace id. Metrics carry
  no `session.id` unless `telemetry.metrics.includeSessionId` is true, so
  they reach a session only by time window.
- Duration is the sum of `qwen-code.interaction` spans (one trace root per
  prompt, including tool approval waits); a span stored twice (same trace
  and span id) counts once. Without spans it is the min-to-max timestamp
  of Qwen logs (`logs qwen-code window`).
- Tokens are the sum of `input_token_count`, `output_token_count`,
  `cached_content_token_count`, and `thoughts_token_count` on
  `qwen-code.api_response` logs (`total_token_count` is not added; an exact
  copy of a log, same session, time, body, and attributes, counts once),
  else `gen_ai.usage.*` and `thoughts_token_count` on
  `qwen-code.llm_request` spans (a span stored twice, same trace and span
  id, counts once), else `qwen-code.token.usage` by `type` (`input`,
  `output`, `thought`, `cache`). That counter belongs to the process, not
  the session: sdf places its points by their own time (a flush after the
  last log goes to the latest session of that process run), adds up process
  runs, and subtracts the run's last point before the session, which is what
  an earlier session in the same process had counted; when that cannot be
  told apart the tokens are unknown (see [known gaps](https://github.com/paulpham157/sdf/blob/main/dev-docs/gaps.md)). Input
  includes cached tokens. With OpenAI-compatible providers (the default)
  output includes thoughts, which Qwen estimates from text when the provider
  does not report them; with the provider's native content API it does not. The totals
  include subagents and the background memory extractor (its spans are
  separate single-span traces with `llm_request.context=standalone`); Qwen
  does not split them out.
- Tool calls come from `qwen-code.tool` spans: wait from the
  `qwen-code.tool.blocked_on_user` child, execution from
  `qwen-code.tool.execution`, joined to the `qwen-code.tool_call` log by call
  id for `success`. Without spans the logs are used, then
  `qwen-code.tool.call.count`. A tool span stored twice (same trace and
  span id) is one call, and a span without both ids is never merged. A
  `qwen-code.tool_call` log stored twice is one call only when it is an
  exact copy (same session, log time, body, and every attribute).
- Cost: Qwen Code exports none. Computed cost is unknown until
  `internal/pricing` has a rule for the Qwen token sources.
- Names are `qwen-code.*`. Metrics drop `session.id` by default. Span names
  follow Claude Code's shape (`interaction`, `llm_request`, `tool`,
  `blocked_on_user`, `execution`, `hook`) with `gen_ai.operation.name`.
  `QWEN_TELEMETRY_*` and `OTEL_EXPORTER_OTLP_ENDPOINT` set the endpoint.
- Qwen Code 0.29.0 marks a `qwen-code.hook` span ERROR, with status message
  "hook runner returned no output without error detail" and `error.type`
  `hook_error`, when the hook runner returns no output. That text is also
  what a timeout, invalid JSON, a silent exit, a spawn failure, or a failed
  HTTP hook produces, so it does not mean the hook was absent. `sdf init
  qwen --write` installs only a Stop hook. At read time, the summary and the
  UI label a span `hook returned no output` when the service is `qwen-code`,
  the span name is `qwen-code.hook`, `hook_event` is `PreToolUse` or
  `PostToolUse`, the span lasted at most 5ms, and the status message is that
  sentence. Selective storage keeps that ERROR status message, so a freshly
  ingested short hook span stays `status=ERROR` and still takes the same
  label. An older row whose status was rewritten and whose `error_bytes`
  is 51 still takes the same label. A longer span stays `status=ERROR`.
  The label is not a tool failure. The stored status, status message, and
  `error.type` stay as ingested. A `Stop` event, any other event, and the
  same span name from another service stay `status=ERROR`. sdf does not read
  `sdf.hook.unconfigured`. The same empty-output sentence was also reported
  for an earlier release (spencerclark.dev, 2026-10-10).

## OpenRouter

Claude Code and Codex can call a free OpenRouter model. The id is the provider slug,
including the `:free` suffix. Do not put the key in a settings file.

Claude Code, in the shell that launches `claude` (and the telemetry variables
from the section above):

```bash
export ANTHROPIC_BASE_URL=https://openrouter.ai/api
export ANTHROPIC_AUTH_TOKEN="$OPENROUTER_API_KEY"
export ANTHROPIC_API_KEY=""
export ANTHROPIC_DEFAULT_SONNET_MODEL="recursive/flint-v1.0:free"
export ANTHROPIC_DEFAULT_HAIKU_MODEL="recursive/flint-v1.0:free"
export ANTHROPIC_DEFAULT_OPUS_MODEL="recursive/flint-v1.0:free"
export ANTHROPIC_DEFAULT_FABLE_MODEL="recursive/flint-v1.0:free"
export CLAUDE_CODE_SUBAGENT_MODEL="recursive/flint-v1.0:free"
claude -p --model "recursive/flint-v1.0:free" "..."
```

`ANTHROPIC_API_KEY=""` keeps Claude from also sending a first-party key.
Claude will warn that the slug is not an Anthropic model. Its `cost_usd` is
Claude Code's own estimate, not OpenRouter's price. A `:free` model is $0 at
OpenRouter.

Codex, in `$CODEX_HOME/config.toml`:

```toml
model = "recursive/flint-v1.0:free"
model_provider = "openrouter"

[model_providers.openrouter]
name = "OpenRouter"
base_url = "https://openrouter.ai/api/v1"
wire_api = "responses"
env_key = "OPENROUTER_API_KEY"
supports_websockets = false

[otel]
environment = "dev"
log_user_prompt = false
exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/logs", protocol = "binary" } }
trace_exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/traces", protocol = "binary" } }
metrics_exporter = { otlp-http = { endpoint = "http://127.0.0.1:4318/v1/metrics", protocol = "binary" } }
```

Run with `codex exec`. Traces and logs arrive. The turn metrics do not, for
the colon reason above. The summary says so and uses `run_turn` for duration
and `codex.sse_event` / `response.completed` for tokens. No `codex.turn_cost`
log was emitted for this model in the 2026-11-10 capture, so cost stays unset.

## Point Pi at it

`sdf init pi` writes HTTP JSON on port 4318, which `sdf serve` accepts:

```bash
npm install -g --ignore-scripts @earendil-works/pi-coding-agent
pi install npm:pi-otel
export OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318
export OTEL_EXPORTER_OTLP_PROTOCOL=http/json
export PI_OTEL_METRICS=1
export PI_OTEL_LOGS=1
export PI_OTEL_SPAN_NAMING=genai
pi --print --provider openrouter --model "recursive/flint-v1.0:free" "..."
```

If the receiver has a token set, also export
`OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer%20$SDF_OTLP_TOKEN"`.

gRPC on port 4317 needs `sdf-server`. `sdf serve` does not listen for gRPC:

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4317
export OTEL_EXPORTER_OTLP_PROTOCOL=grpc
```


## Grok Build

sdf supports xAI's official Grok Build, the `grok` binary
([xai-org/grok-build](https://github.com/xai-org/grok-build)), not the
community npm package `grok-dev`
([superagent-ai/grok-cli](https://github.com/superagent-ai/grok-cli)).
sdf's name for this agent is `grok`. `sdf init grok` is the setup command.
Summaries and the UI say `grok`.

Grok Build builds its OTLP resource with `Resource::builder_empty()` and a
fixed service name (`xai-grok-telemetry` `build_resource` and
`xai-grok-otel` `build_base_resource` at grok-build `2bdd1d6`).
`OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` are not applied, and
`TelemetryConfig` / `~/.grok/config.toml` has no key for that name, so
`sdf init grok` does not try to set one. sdf stores the resource as sent
and reports the session tool as `grok`. Grok Build hard-codes service.name
`grok-cli` on the wire, so raw rows and `sdf summary` show `service: grok-cli`,
which sdf classifies as tool `grok`. Stored rows are not rewritten.
`sdf init grok --write` replaces `hooks/sdf-session.json` when an older sdf
wrote that file, so the hook posts `grok` once.

Grok Build 2.0 and later installs one binary under four names: `grok`,
`agent`, `cursor-agent`, and `gork` (`cursor-agent --version` prints
`grok 2.0.13 ...`), and Cursor's CLI is now that Grok Build TUI. They are not
separate `sdf init` targets. `sdf init cursor`, `cursor-agent`, `agent`, and
`gork` are refused with a pointer to `sdf init grok`; sdf does not guess
those names as agents. Grok 2.0's shell tool also sets `CURSOR_CONVERSATION_ID`
to the same id as `GROK_SESSION_ID` (checked live on 2.0.13). The git hook
reads `GROK_SESSION_ID` only, so a commit from that shell is attributed once,
to `grok`, and `CURSOR_CONVERSATION_ID` on its own attributes nothing.
Grok 2.0 keeps a session transcript, when it writes one, under
`~/.grok/agent-host/projects/<slug>/agent-transcripts/<session-id>/`.
sdf reads that transcript for tool-write paths. It does not take prompt
text from it ([research note](https://github.com/paulpham157/sdf/blob/main/dev-docs/research/user-prompt-extraction.md)).
Reasoning text is not in that transcript. sdf reads it from
`~/.grok/agent-host/sessions/<session-id>/session.sqlite`, read-only
(see [receiver.md](receiver.md#grok-reasoning-and-claude-code-thinking)). The text is what the
provider returns, often a short summary with a bold heading, and many
blocks are empty. Claude Code stores thinking in local transcripts
under `~/.claude/projects/**/*.jsonl`. Each assistant `thinking` block
has keys `type`, `thinking`, and `signature`. sdf stores the non-empty
`thinking` text as `sdf.session.reasoning` and does not store
`signature` (see [receiver.md](receiver.md#grok-reasoning-and-claude-code-thinking)).

> Mapping below was first sketched from the public xAI guide
> [Monitoring Usage (External OpenTelemetry)](https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md)
> (`grok_code.schema.version = v1`, status alpha) and then corrected against
> an authenticated `grok` 1.0.92 session on 2026-11-23 (Asia/Bangkok). Also
> checked with 2.0.13 (Cursor login) on 2026-12-07.

A custom model is in [Grok Build through a gateway](#grok-build-through-a-gateway).

Grok Build's external stream is **metrics and logs only** when both the master
switch and an exporter are set (spans: see **Traces** below):

```bash
export GROK_EXTERNAL_OTEL=1
export OTEL_METRICS_EXPORTER=otlp
export OTEL_LOGS_EXPORTER=otlp
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
export OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318
grok
```

If the receiver has a token set, also export
`OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $SDF_OTLP_TOKEN"`. The
literal space always works; 1.0.92 also accepted `%20` (see
[Optional receiver token](#optional-receiver-token)).

Set `GROK_EXTERNAL_OTEL=1`, `OTEL_LOGS_EXPORTER=otlp`, and
`OTEL_METRICS_EXPORTER=otlp` in the shell that launches `grok`.
`sdf init grok --write` still writes the same keys under `[telemetry]`.
A signed-in grok 1.0.92 exported from that table alone (the 2026-11-23
check below). One later run, a custom model and no xAI login, exported
18 logs and 62 metrics, and no traces, once those three variables were set.
`sdf init grok --check` says the table alone may not be enough when the
shell does not have them. The external stream has no traces exporter.

The export's resource service name is fixed by Grok Build. sdf stores that value and reports the session tool as `grok`. Events always carry `session.id`; metrics do
too unless `OTEL_METRICS_INCLUDE_SESSION_ID=0`. Startup metrics
(`grok_code.startup.*`) in the live capture had no `session.id` and stay
unattributed even when they overlap a session window.

The published guide said there was no cost metric. The live 1.0.92 session
exported `grok_code.cost.usage` in USD (sum of delta points).
`grok_code.api_request` also carried `cost_usd_micros` and, on some events,
`cache_creation_tokens` (0 in that session), which the public field list
omitted. Agent-reported cost prefers the metric, then the sum of
`cost_usd_micros / 1_000_000`. A 2.0.13 Cursor login had neither
`grok_code.cost.usage` nor `cost_usd_micros`, so sdf computes cost.

Token counts come from `grok_code.token.usage` (`type` = `input` \| `output`
\| `reasoning` \| `cache_read`) or, if those points are missing, from
`grok_code.api_request` token fields. Live rates matched OpenRouter only
when `cache_read` is treated as a subset of `input` and `reasoning` as a
subset of `output`. A model id such as `grok-4.7` may suffix-match
`x-ai/grok-4.7`. That catalog row has a `min_prompt_tokens` 200000
override: below the threshold base rates apply, an `api_request` at or
above it uses the override rates, and a metric-only aggregate at or above
it stays unknown (see `docs/summary.md`).

Tool calls come from `grok_code.tool_result` (`tool_name`, `success`,
`duration_ms`, `tool_use_id`). Duration prefers
`grok_code.session_end.duration_secs`, then the sum of
`grok_code.turn_completed.duration_ms`.

Live logs arrived with an empty body and no `event.name` attribute. sdf
reads the OTEL `LogRecord.event_name` field at ingest, and the summary
also infers `grok_code.*` event names from attribute shapes so already
stored unnamed records still summarize. The live model was `grok-4.7`.
`tool_decision` used the name `search_replace` for two calls whose later
`tool_result` used `write`.

The official protocol list includes `grpc`, which needs `sdf-server`.
`sdf serve` does not accept it. A cheap gRPC check is recorded in the
2026-11-23 notes when it was run; http/protobuf is the documented default
and was used for the live capture.

**Working directory.** Grok Build's telemetry carries none. The session hook
that `sdf init grok --write` installs supplies it instead: Grok's hook input
has `workspaceRoot` (the git toplevel of the session directory) and `cwd`,
and the hook posts that path in its `sdf.session` log, where it is stored as
`sdf.session.cwd` and used like any exported working directory (details and
sources in [docs/receiver.md](receiver.md#one-step-setup)). Without the hook
there is no checkout for a Grok session. Why the telemetry cannot carry one,
checked against the public source at `xai-org/grok-build` commit `2bdd1d6`
(synced 2026-09-29):

- The resource is a fixed set: `service.name`, `service.version`,
  `client.version`, `app.entrypoint`, `terminal.type`,
  `grok_code.schema.version`; Grok Build 2.x adds `grok_code.release_line` and
  `grok_code.release_channel` (a live 2.0.13 run sent `unified` for both and
  `service.version` `2.0.13 (c886b8920efa, public 1.0.104)`; the guide's example for the
  older public line is `public` / `stable`). sdf stores them as resource
  attributes and does not interpret them. 2.x metric data points repeat
  `grok_code.release_line` as an attribute
  ([guide L207-L215](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md#L207-L215),
  [`build_resource`](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-telemetry/src/external/providers.rs#L131-L154)).
- `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` are ignored on purpose. The resource is built with
  `Resource::builder_empty()` so the env detector never runs, and `TelemetryConfig` has no service-name field. `sdf init grok` does not set one.
  ([guide L119-L120](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md#L119-L120),
  [providers.rs L132](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-telemetry/src/external/providers.rs#L132)).
  `sdf init` cannot add a cwd attribute that way.
- Log attributes are a closed enum with no cwd, workspace, or repository key
  ([schema.rs L74-L196](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-telemetry/src/external/schema.rs#L74-L196)).
  `grok_code.session_start` has only the boolean `is_git_repo`
  ([guide L287](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md#L287)).
- `grok_code.tool_result` `file_path` is a per-tool file, sent only with
  `OTEL_LOG_TOOL_DETAILS=1` ([guide L99](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md#L99)), and `$HOME` is rewritten
  to `~` ([guide L312-L313](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md#L312-L313),
  [`redact_user_paths`](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-secrets/src/sanitizer.rs#L182-L185)).
  `sdf init grok` turns that gate on so file paths arrive. sdf does not
  guess a checkout from the path.

With the hook installed, a Grok session links by the heuristic (one commit
in the session window), by the git hook, or by a trailer, with no `--repo`,
and a `--repo` that names a different checkout leaves it unlinked as for
other agents. Without the hook, use `sdf summary --repo PATH`: with one
commit in the session window the link is `heuristic`. In that case the
outcome reason says Grok's telemetry has no working directory and names both
`sdf init grok --write` and `--repo`.

**Traces.** Grok Build's external OTEL stream has no traces exporter
([guide L175-L176](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md#L175-L176)). Grok also has an internal span pipeline
that normally goes to xAI. It can be pointed at sdf; this was checked live
with `grok` 1.0.92 headless (`grok -p`) on 2026-11-23:

```bash
export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://127.0.0.1:4318/v1/traces'
# Replaces the xAI bearer. The space after :- is the value when
# SDF_OTLP_TOKEN is unset or empty. An empty header leaves the xAI bearer.
export GROK_INTERNAL_OTLP_HEADERS="Authorization=Bearer ${SDF_OTLP_TOKEN:- }"
```

`sdf init grok` prints those two lines for the shell that launches `grok`.
It does not write them into `config.toml`, an env table, or the session
hook, and `--write` does not change that. The header line expands
`SDF_OTLP_TOKEN` and does not read `SDF_OTLP_TOKEN_FILE`. How to turn the
receiver token on, and which variable that shell must set, is in
[docs/receiver.md](receiver.md#hooks-and-the-token).
`sdf init grok --check` adds one line. The endpoint half is true only when
`GROK_INTERNAL_OTLP_TRACES_ENDPOINT` equals that traces URL with nothing
added or removed. The header half is true only when
`GROK_INTERNAL_OTLP_HEADERS` is non-empty after trimming. The line does not
print the header value, and a missing variable does not change the exit code.
A host other than `localhost`, an address in `127.0.0.0/8`, or `::1` also
prints that internal spans send `x-userid`, `x-teamid`, and
`x-grok-client-version`.

- Point the internal pipeline with `GROK_INTERNAL_OTLP_TRACES_ENDPOINT` (used
  verbatim) and `GROK_INTERNAL_OTLP_HEADERS`. Repointing it via
  `OTEL_EXPORTER_OTLP_ENDPOINT` / `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is
  deprecated; use the `GROK_INTERNAL_OTLP_*` variables instead (wording from
  the 2.0.13 binary). Older releases could share `OTEL_EXPORTER_OTLP_*` with
  the product's analytics pipeline. That fallback is not "only while
  `GROK_EXTERNAL_OTEL` is off." In 2.0.13, when `GROK_EXTERNAL_OTEL` is set,
  product analytics ignores those vars, and the CLI refuses to activate the
  external stream if the internal trace pipeline already consumed them
  (bundled monitoring guide, migration note).
- Without the header override every export carries `Authorization: Bearer`
  with the user's xAI token. `GROK_INTERNAL_OTLP_HEADERS` is applied after
  it and replaces it ([xai-grok-otel config.rs L87-L93](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-otel/src/config.rs#L87-L93)).
  In the live run the receiver had a token set and every `/v1/traces` POST
  returned 200, so the override reached it. `x-userid`, `x-teamid`,
  `x-grok-client-version`, and the token-auth header are still
  sent ([config.rs L53-L95](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-otel/src/config.rs#L53-L95)).
  sdf reads headers only to check the token and never stores them; no
  stored row in the live database contained the token or `Authorization`.
- On the public grok-build tree, spans are exported only when Grok has a
  usable login and its telemetry mode has session metrics on
  ([provider.rs L164](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-otel/src/provider.rs#L164)).
  This rule is from the 1.0.92 live run, not from unified 2.0.19.
  Unauthenticated, no spans arrived. Signed in on that run, spans arrived
  with and without `GROK_TELEMETRY_ENABLED=true`. Turning Grok telemetry
  on also sends
  Grok's own analytics to xAI. `OTEL_TRACES_EXPORTER=none` turns these spans
  off ([endpoints.rs L212-L219](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-config/src/endpoints.rs#L212-L219)).
  A Cursor login with 2.0.13 sent no internal spans. Checked again on
  2026-12-11 with Grok Build 2.0.19 (public grok 1.0.110), a Cursor login,
  no `--oauth`, and trace upload off. `grok-cli` logs and metrics still
  reached sdf. Internal spans did not. Grok's log said `Traces stays local
  under privacy mode 0`. The same run set
  `GROK_TELEMETRY_ENABLED=session_metrics`,
  `GROK_INTERNAL_OTLP_TRACES_ENDPOINT`, `GROK_INTERNAL_OTLP_HEADERS`
  (replacing the xAI bearer), and a stand-in `GROK_DEPLOYMENT_KEY` together.
  xAI rejected that key, and there was still no `POST /v1/traces`. Those
  settings did not open the privacy mode 0 gate. Public grok 1.0.106,
  without a Cursor login, sent spans only when three settings were present
  together: `GROK_TELEMETRY_ENABLED=session_metrics`, a non-empty
  `GROK_DEPLOYMENT_KEY` (a stand-in key was rejected by xAI and still opened
  the exporter), and both `GROK_INTERNAL_OTLP_*` variables. The same run
  without `GROK_DEPLOYMENT_KEY` stored no spans. Those three settings do
  not open the privacy mode 0 gate on unified 2.0.19. `sdf init grok` only
  prints the two `GROK_INTERNAL_OTLP_*` lines and does not write them into
  a file. Setting
  them does not open privacy mode 0. Do not enable trace upload
  (`[telemetry] trace_upload` / `GROK_TELEMETRY_TRACE_UPLOAD`). That switch
  sends product upload to xAI. It is not the local OTLP switch. The session
  hook attaches only `SessionStart`, `SessionEnd`, and `Stop`. It has no
  parent span id, no model, no token counts, and no ttft, so it cannot stand
  in for this span tree. The external stream already has
  `grok_code.tool_result`, `grok_code.token.usage`, and `grok_code.turn.ttft`.
- This schema is internal to Grok and undocumented. The names below are what
  1.0.92 sent; a newer release can change them. 2.0.13 (Cursor login) sent
  none, so these names were not rechecked. 2.0.19 under privacy mode 0 also
  sent no spans, so the names were still not rechecked from a capture. The
  binary also contains the span names `grok_code.interaction`, `grok_code.tool`,
  `grok_code.tool.blocked_on_user`, and `grok_code.tool.execution` (with the
  attribute names `span.type`, `session.id`, `prompt.id`, and
  `interaction.sequence` on the interaction). sdf accepts both sets and treats the
  new ones like the Claude Code spans of the same names: `grok_code.interaction`
  is the prompt, `grok_code.tool` the call, `grok_code.tool.blocked_on_user` its
  approval wait, and `grok_code.tool.execution` its run time. That mapping
  comes from the names only; no 2.x span has been captured, so the real parent
  and child layout is unverified.

Resource: `service.version` (`1.0.92 (b06756fd6256)`),
`client.name` (`grok-pager`), `client.version`, `app.entrypoint`
(`headless`), `terminal.type`, `host.arch`, `os.type`, `os.version`, and
`user.id` / `team.id` (also `organization.id`, `api_key.id`, `deployment.id`
when known, [config.rs L96-L106](https://github.com/xai-org/grok-build/blob/2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8/crates/codegen/xai-grok-otel/src/config.rs#L96-L106)).
No working directory, on the resource or on any span. The only path seen was
`file_path` on `tool.search_replace`.

The session id is the snake_case span attribute `session_id`, not
`session.id`. It is on `agent.prompt`, `session`, `session.spawn`,
`session.process_conversation_turn`, `tools.execute`, `tool.execution`, and
a few `session.*` spans. sdf reads `session_id` only on Grok Build spans; the
rest of a trace joins by trace id, and parentless spans (for example
`sampling.stream_decode`) by the session's time window. One prompt produced
about 230 spans in some 40 traces. The prompt trace:

```text
agent.prompt                                session_id
  session.handle_prompt
    session.process_conversation_turn       session_id, model_id, input_tokens, output_tokens, cache_read_tokens, stop_reason, request_id
      turn.sampling                         one model request
        http.create_response_stream         model_id, success, status_code, ttft_ms, endpoint
      tools.execute                         one tool batch; session_id, model_id
        permission.wait
        tool.decision                       tool_name, tool_use_id, decision
        tool.execution                      tool_name, tool_use_id (= tool_call_id), success, outcome, tool_id, tool_input_size_bytes, tool_result_size_bytes
          tool.search_replace | tool.run_terminal_cmd | ...
```

Startup (`startup.*`, `session.new_session`, `session.spawn`) is a separate
trace, and teardown (`session_end.*`) hangs off a `session` span.

[![Grok Build internal spans that sdf summary keeps by default: agent.prompt, session.process_conversation_turn, turn.sampling, http.create_response_stream, tools.execute, permission.wait, and tool.execution.](diagrams/13-grok-spans.png)](diagrams/13-grok-spans.png)

Source: [13-grok-spans.tldr](diagrams/13-grok-spans.tldr) (open in [tldraw](https://www.tldraw.com); the official file extension is `.tldr`).

sdf's default tree keeps `agent.prompt`, `session.process_conversation_turn`,
`turn.sampling`, `http.create_response_stream`, `tools.execute`,
`permission.wait`, and `tool.execution`; `--all-spans` shows the rest. Tool
calls come from `tool.execution` joined to `grok_code.tool_result` on
`tool_use_id` (source `traces tool.execution; logs grok_code.tool_result`).
When there is no `session_end` or `turn_completed` log, duration is the sum
of `agent.prompt` spans. Tokens and cost still come from the external metrics;
the span token attributes are not added. Model requests outside the prompt
trace (a `grok-4.6` request, a failed request) show as extra
`http.create_response_stream` roots. The hand-written sample
`tests/samples/grok_traces.json` (`sdf.fixture=sample`) follows these shapes;
it is not the capture.

Also seen in that run: the external stream accepted
`OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer%20$SDF_OTLP_TOKEN"` (logs
and metrics POSTs returned 200 with a receiver token set), so 1.0.92 decodes
`%20` there. A literal space always works (see
[Optional receiver token](#optional-receiver-token)).

## Using a custom or OpenAI-compatible gateway

These notes are how each agent was pointed at an OpenAI-compatible gateway
(TokenRouter, `https://api.tokenrouter.com`, with `/v1/chat/completions`,
`/v1/responses`, and an Anthropic-style `/v1/messages` whose base is
`https://api.tokenrouter.com` with no `/v1`). The placeholders are `$TOKENROUTER_API_KEY` and `<GATEWAY_API_KEY>`.
Do not write a key into a config file. A model id that is not in the price table has computed cost
`unknown` (see [Computed cost](summary.md#computed-cost)). It is not `$0`.

### Claude Code through a gateway

Claude Code appends `/v1/messages` itself, so the base has no `/v1`.

```bash
export ANTHROPIC_BASE_URL=https://api.tokenrouter.com
export ANTHROPIC_AUTH_TOKEN="$TOKENROUTER_API_KEY"
export ANTHROPIC_MODEL="<model id>"
```

`ANTHROPIC_API_KEY=""` keeps Claude from also sending a first-party key.
The same variables, with an OpenRouter base, are in [OpenRouter](#openrouter).

### Codex CLI through a gateway

Codex talks to a custom provider through `model_providers` in
`$CODEX_HOME/config.toml`. The Responses API is `wire_api = "responses"`.
`env_key` names the environment variable. It is not the key.

```toml
model = "<model id>"
model_provider = "tokenrouter"
model_reasoning_effort = "low"

[model_providers.tokenrouter]
name = "TokenRouter"
base_url = "https://api.tokenrouter.com/v1"
wire_api = "responses"
env_key = "TOKENROUTER_API_KEY"
```

In our test, Codex succeeded with these flags:

```bash
codex exec -c web_search='"disabled"' -c features.multi_agent=false -c features.goals=false "..."
```

and with `model_reasoning_effort = "low"` in the config above. Codex skips
every sdf hook until it is trusted in `/hooks`, including the session open,
the session close, and the decision brief. `codex exec` silently skips
unreviewed hooks. Read the hook command before trusting it.

### Qwen Code through a gateway

Qwen Code takes an OpenAI-compatible chat endpoint from the environment.
`--auth-type openai` selects that provider.

```bash
export OPENAI_BASE_URL=https://api.tokenrouter.com/v1
export OPENAI_API_KEY="$TOKENROUTER_API_KEY"
export OPENAI_MODEL="<model id>"
qwen --auth-type openai
```

`sdf init qwen --write` installs only a Stop hook. A PreToolUse or
PostToolUse span whose runner returned no output is labeled
`hook returned no output` when the summary is read. The stored span stays
`status=ERROR`. See the Qwen Code section above.

### Pi through a gateway

Pi reads `~/.pi/agent/models.json`. `api` is `openai-completions` for
`/v1/chat/completions`. `apiKey` accepts `$TOKENROUTER_API_KEY`,
`${TOKENROUTER_API_KEY}`, a literal key, or a command such as
`!printenv TOKENROUTER_API_KEY`. A bare name, with no `$`, `${}`, or `!`,
is sent as the key and the gateway returns 401. The working run set
`contextWindow` and `maxTokens`, and set `supportsDeveloperRole` and
`supportsReasoningEffort` to false. Use the model's own limits.

```json
{
  "providers": {
    "tokenrouter": {
      "baseUrl": "https://api.tokenrouter.com/v1",
      "api": "openai-completions",
      "apiKey": "!printenv TOKENROUTER_API_KEY",
      "models": [
        {
          "id": "<model id>",
          "name": "<model id>",
          "contextWindow": 128000,
          "maxTokens": 8192,
          "compat": {
            "supportsDeveloperRole": false,
            "supportsReasoningEffort": false
          }
        }
      ]
    }
  }
}
```

### Grok Build through a gateway

Grok reads a custom model from `[model.<name>]` in `~/.grok/config.toml`
(`$GROK_HOME/config.toml`). `base_url` includes `/v1`. `env_key` names the
variable. `api_key` in the file would be the key itself, so leave it out.
`api_backend` defaults to `chat_completions`. `responses` and `messages`
are the other values.

```toml
[model.tokenrouter]
model = "<model id>"
base_url = "https://api.tokenrouter.com/v1"
name = "TokenRouter"
env_key = "TOKENROUTER_API_KEY"
```

One run with this kind of model and no xAI login exported 18 logs and 62
metrics, and no traces, once `GROK_EXTERNAL_OTEL=1`,
`OTEL_LOGS_EXPORTER=otlp`, and `OTEL_METRICS_EXPORTER=otlp` were set in the
shell. See the Grok Build section above.

Computed cost for every agent above is `unknown` when `<model id>` is
missing from the price table. See [Computed cost](summary.md#computed-cost).
