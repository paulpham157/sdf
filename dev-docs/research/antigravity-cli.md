# Antigravity CLI (`agy`) for SDF

Checked 2026-12-04 against local **agy 1.5.23**
(`/Users/paulpham157/.local/bin/agy`), installed builtin skill docs under
`~/.gemini/antigravity-cli/builtin/skills/`, live config under `~/.gemini/`,
and first-party pages
[Hooks](https://antigravity.google/docs/hooks.md) (same path without `.md`
also 200) plus upstream
[google-antigravity/antigravity-cli#366](https://github.com/google-antigravity/antigravity-cli/issues/366)
(still **OPEN**). Gemini CLI contrast is from
[telemetry.md](https://github.com/google-gemini/gemini-cli/blob/main/docs/cli/telemetry.md)
and SDF's existing Gemini path in
[docs/agents.md](../../docs/agents.md) / `internal/setup`. This note is for
implementing [issue #386](https://github.com/paulpham157/sdf/issues/386). It
does not decide the init shape.

## Identity

`agy` is Google Antigravity's terminal coding agent. The binary name is
`agy` (`agy --help`, version `agy --version` → `1.5.23`). It is not Gemini
CLI: Gemini is `@google/gemini-cli` with a separate Node telemetry pipeline
into `~/.gemini/settings.json`. Both products share the `~/.gemini/` tree.

| Path | Role (CLI) | Source |
| --- | --- | --- |
| `~/.gemini/config/hooks.json` | Global lifecycle hooks | [Hooks (CLI)](https://antigravity.google/docs/hooks.md); local skill `agy-customizations/docs/hooks.md` |
| `.agents/hooks.json` | Workspace hooks (also `.agent/`, `_agents/`, `_agent/` discovery roots for customizations) | Official hooks page; `agy-customizations/SKILL.md` |
| plugin `hooks.json` | Plugin-bundled hooks | Official hooks page; `agy-customizations/docs/plugins.md` |
| `~/.gemini/antigravity-cli/` | CLI app data (`brain/`, `conversations/`, `settings.json`, logs) | Official hooks page (`<app_data_dir>`); live layout |
| `~/.gemini/antigravity-cli/settings.json` | CLI settings (e.g. `model`, `permissions`, `trustedWorkspaces`) — **hooks are not loaded from here** | Official hooks page: "Hooks in `~/.gemini/antigravity-cli/settings.json` aren’t loaded"; live file |
| `~/.gemini/settings.json` | Shared Gemini-tree settings (MCP, etc.). Gemini CLI's `telemetry` / `hooks` live here; agy does not treat this as its hook file | Live file; Gemini [configuration](https://github.com/google-gemini/gemini-cli/blob/main/docs/reference/configuration.md) |
| `~/.gemini/config/` | Global customization root (hooks, plugins, mcp, projects) | `agy-customizations/SKILL.md` |
| `~/.gemini/antigravity/` | Antigravity **App** app data (not CLI) | Official hooks page |
| `~/.gemini/antigravity-ide/` | Antigravity **IDE** app data | Official hooks page |

Trusted workspaces: local CLI settings store an array
`trustedWorkspaces` of absolute paths
(`~/.gemini/antigravity-cli/settings.json`). The binary embeds the string
`Skipping customization %s because the workspace environment is untrusted`
and the settings key `trustedWorkspaces`
(`json:"trustedWorkspaces,omitempty"`). Live [#391](https://github.com/paulpham157/sdf/issues/391)
probe (agy 1.5.23, 2026-12-04): workspace `.agents/hooks.json`
**still loaded** under session `--settings '{"trustedWorkspaces":[]}'`
(with and without `--add-dir`) for a temp cwd outside the user's
persistent trusted list; `cli.log` showed named hooks loaded and
SessionStart/Stop dumps were written. So the init warning that "hooks
load only for trusted folders" is **over-strong for workspace hooks** in
print mode. Which customization types (skills/plugins/global
`~/.gemini/config/hooks.json`) are actually skipped when untrusted remains
**partially open** — this probe did not isolate global-hook skip behavior.

SDF scope for #386 is the **CLI** (`agy`), not the Antigravity App or IDE.
Those share hook schema language but different `<app_data_dir>` roots.

## Telemetry / OTLP

Native user OTLP: **none** in 1.5.23.

- `agy --settings '{"telemetry":{"enabled":true}}' …` fails immediately with
  `Error: --settings: unknown setting "telemetry"` (live, 2026-12-04).
- Upstream feature request
  [#366](https://github.com/google-antigravity/antigravity-cli/issues/366)
  remains **OPEN** (last activity 2026-12-02). Reporter and commenters tried
  `OTEL_EXPORTER_OTLP_*` with `--print` and saw no export; that claim is
  consistent with the unknown `telemetry` setting but was not re-probed with
  a local collector in this check.
- Product UI string `Enable Telemetry` appears in `agy changelog` and binary
  strings. That is Google product telemetry opt-in, not a Gemini-compatible
  `telemetry.otlpEndpoint` block. Do not conflate it with
  `sdf init gemini`'s writes.

Gemini CLI contrast (for what agy does **not** offer): Gemini enables OTLP
via the `telemetry` object in `~/.gemini/settings.json` and
`GEMINI_TELEMETRY_*` env vars
([telemetry.md](https://github.com/google-gemini/gemini-cli/blob/main/docs/cli/telemetry.md)).
`sdf init gemini` merges that block and an `AfterAgent` Stop-style hook into
the same `settings.json` (`internal/setup` `gemini()`). agy rejects that
settings key and does not load hooks from that file.

Practical export path for SDF today: **lifecycle hooks** that POST session
edges (and optionally tool/stop signals) to the local receiver, same pattern
as Claude/Codex session hooks — not an agent-native OTLP exporter.

## Hooks

### Paths and merge

| Layer | File |
| --- | --- |
| Workspace | `.agents/hooks.json` at project root |
| Global | `~/.gemini/config/hooks.json` |
| Plugin | installed plugin's root `hooks.json` |

Named top-level keys are hook bundles. Multiple named hooks for the same
event merge and run sequentially; `"enabled": false` disables one named
bundle without deleting it
(installed
`~/.gemini/antigravity-cli/builtin/skills/agy-customizations/docs/hooks.md`;
same schema on the [public hooks page](https://antigravity.google/docs/hooks.md)).
Inspect loaded hooks in the TUI with `/hooks`.

Timeouts are in **seconds** (default `30`). Handler `type` is only
`"command"` today (local limitations section). Commands run via `sh -c` /
`cmd /c`; cwd is the directory containing that `hooks.json`; `~` expands.

Priority among customization discovery layers (skills/rules/plugins/hooks
as a system): workspace hierarchical → declared workspace configs → global
`~/.gemini/config/` → built-in → global declared
(`agy-customizations/SKILL.md`). Exact hook conflict resolution when the
same **name** exists at workspace and global is **needs verification**
beyond "named hooks merge for the same event".

### Event catalog

Documented in both public and local hooks docs:

| Event | When | Matcher | Notes for SDF |
| --- | --- | --- | --- |
| `SessionStart` | Once when a new conversation starts, before first model call | ignored | Open edge |
| `PreToolUse` | Before a tool runs | tool name regex | **Gate**; `decision` required |
| `PostToolUse` | After a tool completes | tool name regex | Passive-friendly (`{}` or optional `overwriteResult`) |
| `PreInvocation` | Before each model call | ignored | Can `terminate` / inject |
| `PostInvocation` | After each model invocation | ignored | Can `force_continue` / `terminate` |
| `Stop` | When the execution loop terminates | ignored | Close-of-turn / gate; not session destroy |

Additional event **`UserPromptSubmit`**: not in the published event table,
but `agy changelog` (1.5.23 notes) mentions Agent Plugins 1.1.0 portable
`hooks.json` validating `UserPromptSubmit`, and the binary contains
`runUserPromptSubmitHooks` / `Not running UserPromptSubmit hooks: …`. Treat
as a newer/plugin-adjacent event. **needs verification** for payload shape
and whether user `~/.gemini/config/hooks.json` can register it outside
plugins.

There is **no** documented `SessionEnd` hook. Binary `SessionEndRequest`
strings are local-harness/proto, not a hooks.json event.

### Stdin fields that matter for SDF

Common fields (public + local docs; camelCase):

| Field | Use |
| --- | --- |
| `conversationId` | Stable UUID for this conversation; primary session key candidate |
| `cwd` | Agent working directory (empty if no workspace) |
| `workspacePaths` | Mounted workspace absolute paths |
| `modelName` | Model id for the invocation |
| `hookEventName` | Event name as in `hooks.json` |
| `transcriptPath` | `…/brain/<conversationId>/.system_generated/logs/transcript.jsonl` under app data |
| `artifactDirectoryPath` | Conversation artifact root |
| `lastUserInput` | Latest user prompt text (PII; do not store unless opt-in) |

`Stop`-only (docs): `executionNum`, `terminationReason`, `error`,
`fullyIdle`, `continuationActive`.

`terminationReason` values documented:
`NO_TOOL_CALL`, `MAX_INVOCATIONS`, `MAX_FORCED_INVOCATIONS`,
`MAX_TOKEN_BUDGET_EXCEEDED`, `ERROR`, `USER_CANCELED`,
`TERMINAL_STEP_TYPE`, `TERMINAL_CUSTOM_HOOK`, `INJECTED_RESPONSE`.

Tool events: `toolCall.id`, `toolCall.name`, `toolCall.args`, `stepIdx`;
`PostToolUse` may include `error`.

`rootConversationId`: **not** listed in the public common-fields table, but
`agy changelog` fixed "custom `hooks.json` command hooks omitting
`rootConversationId` (including inside subagents)", and conversation
metadata in the conversations skill includes
`parentConversationId` / `rootConversationId`. Binary protobuf/json tags
confirm the field name. Live [#391](https://github.com/paulpham157/sdf/issues/391)
root-conversation probe (print mode): present on both `SessionStart` and
`Stop`, and **equal** to `conversationId`. Subagent turns were not probed.

### Stdout contracts (dangers)

| Event | Safe passive output | Dangerous if wrong |
| --- | --- | --- |
| `SessionStart` | `{}` or omit inject | `injectSteps` mutates trajectory |
| `PreToolUse` | Must include `decision` (`allow` / `auto_approve` / `deny` / `ask` / `force_ask` / `deny_unless_prior_grant` on public docs; local skill omits some values — prefer public) | Missing/invalid `decision` denies or blocks tools; never install telemetry-only here without always returning allow |
| `PostToolUse` | `{}` | `overwriteResult` rewrites what the model sees |
| `PreInvocation` / `PostInvocation` | `{}` / empty inject | `terminationBehavior`, injects |
| `Stop` | `decision` required; **any value other than `"continue"` allows stop** | `"continue"` re-enters the loop; `reason` becomes a system message |

**Stop gate polarity is inverted vs Claude/Codex/Gemini/Qwen as SDF speaks
them today.** SDF's default `sdf hook stop` prints
`{"decision":"block","reason":"…"}`
(`internal/cli/hook_stop.go`). For agy, `"block"` is **not** `"continue"`,
so it would **allow** the stop. Agy's continue-loop signal is
`{"decision":"continue","reason":"…"}`. Live [#391](https://github.com/paulpham157/sdf/issues/391)
confirmed refuse-stop: a Stop hook returning
`{"decision":"continue","reason":"…"}` caused a second Stop on the same
conversation (`executionNum` 0 → 1) and the model ran again (response
repeated). Docs advertise `continuationActive` as the loop guard, but in
that same probe **`continuationActive` stayed `false` on both Stop
payloads** while `executionNum` advanced. Do **not** gate solely on
`continuationActive == false` for 1.5.23 print-mode Stop reminders —
prefer `executionNum == 0` (or treat `executionNum > 0` as already
reminded), and still respect agy's continuation cap (changelog default
10). Mapping for `sdf hook stop --agent agy` must be a dedicated branch,
not reuse of the Gemini/`block` writer.

## Session boundaries

| Edge | Signal | Notes |
| --- | --- | --- |
| Open | `SessionStart` hook | Once per new conversation; carries `conversationId` |
| Turn / loop end | `Stop` hook | Fires when the execution loop terminates; can `continue` |
| Session destroy / process exit | **No hook** documented | Crash/kill loses the edge, same class of gap as other agents |
| Subagent | Own `conversationId`; link via `rootConversationId` / parent metadata | Changelog + conversations skill; live subagent payload still **needs verification** |

SDF should key the session on **`conversationId`** for the conversation that
owns the tools/turns. For rollups across subagents, prefer
`rootConversationId` when present (live on root turns; subagent still
unverified).

Unlike Claude/Codex, there is no `SessionEnd` twin. Using `Stop` as a soft
close is reasonable for summary windows but over-fires on every natural
turn end (`NO_TOOL_CALL`) unless the hook only posts when `fullyIdle` and
not already in a Stop-continuation (`executionNum > 0` live; docs also
mention `continuationActive`), or posts open on `SessionStart` and lets the
collector infer close from silence / last record — **design choice, not
settled**.

Print-mode (`agy -p`) creates a real conversation id (live probe
`conversation_id` in JSON output matched a `brain/<id>/…/transcript.jsonl`
and `conversations/<id>.db` under `~/.gemini/antigravity-cli/`). Live
[#391](https://github.com/paulpham157/sdf/issues/391): **`-p` does fire
`SessionStart` and `Stop`** when a workspace `.agents/hooks.json` is
present (throwaway dump hooks under a temp project; user
`~/.gemini/config/hooks.json` left unchanged).

## Usage / tokens / cost / quota

| Surface | What it gives | Verified |
| --- | --- | --- |
| `agy -p … --output-format json` | Per-run `usage`: `input_tokens`, `output_tokens`, `thinking_tokens`, `cache_read_tokens`, `total_tokens`, plus `conversation_id`, `duration_seconds`, `num_turns` | Live 2026-12-04, agy 1.5.23, prompt `Reply with exactly: ok` |
| `agy usage --json` (also `agy -p /usage`) | Account **quota** groups/buckets (`remaining_fraction`, `reset_time`), not per-session tokens. Top-level wrapper still has a zeroed `usage` object when invoked as the usage command | Live 2026-12-04 |
| Interactive OTLP token metrics | None native | `#366` open; `telemetry` setting rejected |
| Hook payloads | No token counts in documented fields | Local + public hooks docs; `#49` still asks for usage on hooks |
| USD cost | Not in print-mode JSON or `agy usage` JSON | Live shapes above |

Implications for `sdf summary`: token/cost columns will stay empty or
"unknown" for interactive agy sessions until either (a) native OTLP lands,
(b) a print-mode-only path is accepted, or (c) a carefully scoped reader of
private conversation DB/protobuf is endorsed (community comments on #366
describe that as fragile; **out of scope** unless SDF explicitly decides).
Quota from `agy usage` is account-level, not session-level, so it does not
map cleanly into per-session summary cost.

## Overlap with `sdf init gemini`

Shared root: `~/.gemini/`.

| Concern | Risk | Mitigation for `sdf init agy` |
| --- | --- | --- |
| `~/.gemini/settings.json` | Gemini init writes `telemetry` + `hooks.AfterAgent`. agy rejects `telemetry` as a setting and does not load hooks from this file | Do **not** write Gemini telemetry or Gemini-shaped hooks for agy. Leave that file alone unless a later live capture proves agy reads a specific key |
| `~/.gemini/config/hooks.json` | agy's global hooks file; unrelated to Gemini CLI hook storage | Own **named** bundle (e.g. `sdf-session` / `sdf-decision-reminder`); merge by name; never wipe sibling named hooks |
| `~/.gemini/antigravity-cli/` | CLI-only app data | Read-only for research; init should not need to mutate brain/conversations |
| Binary / product name | Users may run both `gemini` and `agy` | Separate `sdf init` agents: `gemini` vs `agy` (alias `antigravity` optional). Separate Stop agent branch |
| Stop semantics | Gemini `AfterAgent` uses `decision: block`/`deny`; agy `Stop` uses `continue` to block exit | Dedicated `sdf hook stop --agent agy` output |

## Recommended SDF surface (options, not a decision)

1. **Init agent name**: `agy` with optional alias `antigravity` / `antigravity-cli`. Keep `gemini` unchanged.
2. **Hooks to install** (into `~/.gemini/config/hooks.json` and/or project `.agents/hooks.json` under a single named block):
   - `SessionStart` → post open to `POST /v1/sessions` (and optional decision brief), fail-open. Passive output for telemetry-only is `{}`.
   - Decision brief on SessionStart **must** use `injectSteps` (see #391
     live lock below); plain brief text is not injected. The installed
     `sdf-agy` brief hook wraps `sdf decision brief` as
     `{"injectSteps":[{"systemMessage":{"systemMessage":"…"}}]}`; skill
     fallback remains when inject is missing or `sdf` is not on `PATH`.
   - `Stop` → optional soft close and/or `sdf hook stop --agent agy` with
     **`continue`/`reason`** polarity; gate on `executionNum == 0` (live),
     not `continuationActive` alone.
   - Optional `PostToolUse` matcher `*` → tool inventory only if summary needs tool names without OTLP; print `{}`.
   - **Do not** use `PreToolUse` for telemetry-only.
3. **Stop-gate feasibility**: Yes, after a dedicated agent branch. Live
   refuse-stop works via `continue`. Prefer gating on `executionNum == 0`
   (and likely `fullyIdle == true`). Cap behavior must respect agy's
   continuation limit (changelog default 10). ADR 0003's
   `continuationActive`-only wording should be revisited after #391.
4. **Summary mapping expectations**: `session id` ← `conversationId`;
   tool ← hook `toolCall.name` if installed; model ← `modelName`;
   termination ← `terminationReason`; tokens/cost ← unknown for interactive
   until #366 or an explicit non-OTLP feed.
5. **Docs gaps to fill when coding**: `docs/agents.md` row (no native OTLP;
   hooks paths; Stop polarity); README init list; `CHANGELOG.md`
   `[Unreleased]`; soften trusted-workspace wording to match #391.

## Live probe (#391, 2026-12-04, agy 1.5.23)

Controlled print-mode probe under a temp project with throwaway
`.agents/hooks.json` dump hooks. Did **not** modify the user's persistent
`~/.gemini/config/hooks.json` or `antigravity-cli/settings.json` (MD5
unchanged before/after). Raw dumps stay under `/tmp` only — not committed
under `tests/samples/`.

| Check | Result |
| --- | --- |
| `-p` fires SessionStart / Stop | **Yes** |
| SessionStart `conversationId` | **Present** (UUID; matches `-p` JSON `conversation_id`) |
| SessionStart / Stop `rootConversationId` | **Present**; equals `conversationId` on root turns |
| Stop `continuationActive` | **Field present**; `false` on natural stop and also `false` on the post-`continue` Stop |
| Stop `executionNum` | **0** then **1** after one `continue` refusal |
| Refuse-stop via `decision: continue` | **Confirmed** (second Stop + model re-entry) |
| SessionStart plain stdout brief | **Not injected** into trajectory / model reply |
| SessionStart `injectSteps` systemMessage | **Injected** (`SYSTEM_MESSAGE` in transcript; model echoed marker) |
| Workspace hooks with session `trustedWorkspaces: []` | Still fired in `-p` |

**Brief inject vs skill-fallback (locked for #391):** install path must emit
SessionStart stdout shaped as `injectSteps` (or keep skill fallback). The
`sdf-agy` brief hook wraps non-empty `sdf decision brief` stdout as
`injectSteps` / nested `systemMessage`; plain brief text alone is not an
agy SessionStart inject.

## Open questions / needs verification

- [x] Live stdin JSON for root `SessionStart` / `Stop`: `conversationId`,
  `rootConversationId`, `continuationActive`, `executionNum`; print-mode
  (`-p`) fires hooks. (Subagent turn still open.)
- [x] Refuse-stop polarity: `continue` re-enters the loop (live).
- [x] SessionStart brief: plain text vs `injectSteps` (locked above).
- [ ] Untrusted cwd: which customizations (skills/plugins/**global** hooks)
  are skipped; workspace `.agents/hooks.json` still loaded under empty
  session `trustedWorkspaces` in #391.
- [ ] Live stdin for a **subagent** turn (`rootConversationId` ≠
  `conversationId`).
- [ ] Whether `UserPromptSubmit` is usable from user `hooks.json` (payload,
  stdout contract). Runtime log key `user_prompt_submit_hooks_latency_ms`
  exists; not exercised.
- [ ] Whether posting session-close on every `Stop` with `NO_TOOL_CALL` is
  acceptable, or close should be inferred / gated on `fullyIdle` only.
- [ ] Hook failure modes: invalid JSON / non-zero exit / timeout on
  `SessionStart` and `Stop` — fail-open or agent-visible error? (Changelog
  notes PostToolUse failures no longer fail the tool; other events
  unspecified here.)
- [ ] Timeout budget for sdf's curl/session POST vs default 30s (Claude uses
  ~1–2s elsewhere).
- [ ] Env vars available inside hook processes (`conversationId` only on
  stdin? any `AGY_*` / session env for git hooks?).
- [ ] Re-check #366 before shipping cost claims; if native OTLP appears,
  revisit whether hooks remain the primary path.
- [ ] Local skill `hooks.md` vs public docs drift (`auto_approve`,
  `deny_unless_prior_grant`, `PostToolUse overwriteResult`) — prefer public
  page + changelog when they disagree; re-diff on the next CLI bump.
- [ ] Interactive (non-`-p`) SessionStart/Stop payloads — assumed same schema;
  not re-dumped in #391.
