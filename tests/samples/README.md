# Sample OTLP payloads

These JSON files are hand-written sample OpenTelemetry data. They are not
recordings of a real Codex or Claude Code session, and they contain no
prompts.

`qwen_*.json` follow Qwen Code v0.28.4's telemetry docs and source
(`QwenLM/qwen-code`, `packages/core/src/telemetry`) with `logPrompts: false`.
They were not captured from a live session: ids are fake and there is no
prompt, request, or response text. The `qwen-code.tool_call` logs do carry
made-up tool arguments and error text (a shell command, a `write_file` body),
because Qwen Code sends those whatever `logPrompts` says. Every such value
contains `SDF-FIXTURE-SECRET`, and the store and e2e tests check that none of
it reaches the database. `qwen_sensitive_*.json` is one more session as sent
when a workspace or system settings file turns `includeSensitiveSpanAttributes`
and `logPrompts` back on: `gen_ai.tool.call.arguments` and `.result` on
`qwen-code.tool`, `gen_ai.input.messages`, `gen_ai.output.messages`, and
`gen_ai.system_instructions` on `qwen-code.llm_request` and a
`gen_ai.client.inference.operation.details` log, and a failing
`qwen-code.hook` span, every value marked `SDF-FIXTURE-SECRET`. It is
written by hand from the GenAI semantic conventions, not captured.

`leak_*.json` is Review's content harness as samples, written by
`leak_gen.py` (run it from the repository root): one
session (`sample-leak-1`) from Qwen Code, Copilot, Grok, Claude Code, Codex,
and Gemini CLI with every content key sdf drops (`prompt`, `request_text`,
`gen_ai.input.messages.0.content`, case variants, nested maps, the
resource, the log body, error text, span status, and metric attributes),
each value marked `SDF-LEAK-NN-...`, next to values that must stay (token
counts, tool names, models, and a Claude Code commit SHA inside
`tool_parameters`). The store and e2e tests check that no marker is stored
by default and that `--store-content` keeps them.

Every resource carries `sdf.fixture=sample`. The shapes follow the attribute
names documented for each tool (see [docs/agents.md](../../docs/agents.md)) so ingest and
summary tests can run without either CLI.

`copilot_traces.json` and `copilot_metrics.json` follow the GitHub Copilot
CLI OpenTelemetry reference on docs.github.com and `copilot help monitoring`
from `@github/copilot` 1.0.114. They were not captured from a live session
(that needs a Copilot subscription). Ids are fake and there is no prompt or
tool content. Copilot CLI has no log signal, so there is no
`copilot_logs.json`.

The Go tests in `internal/summary/live_shapes_test.go` build a second sample
in code, also marked `sdf.fixture=sample`, whose field names follow a live
OpenRouter capture. It covers Claude Code and Codex. The Codex half uses
`service.name=codex_exec`, `exec_command` spans, and exporter error logs for
`codex.turn.token_usage`, `codex.turn.cost_microusd`, and
`codex.turn.e2e_duration_ms` on the model id `recursive/flint-v1.0:free`. It is
not that capture: the ids are fake and there is no prompt text.

`opencode_*.json` and `pi_*.json` follow the attribute names seen from
OpenCode v2 (`@opencode/cli`) and from Pi with the `pi-otel` extension.
They are hand-written too: session ids, span ids, and tool call ids are
fake, and there is no prompt text and no credential.

`gemini_*.json` follow Gemini CLI's published telemetry
([docs/cli/telemetry.md](https://github.com/google-gemini/gemini-cli/blob/main/docs/cli/telemetry.md))
and its source (`packages/core/src/telemetry`) at
google-gemini/gemini-cli `eecccfcd5aff25de5e78135ca20f7abe3f566955`
(0.71.0-nightly): `service.name=gemini-cli`, `event.name` on every log,
cumulative metrics with `session.id`, and `llm_call` / `tool_call` spans with
`gen_ai.conversation.id`, as sent over OTLP/HTTP JSON with
`telemetry.logPrompts=false` and `telemetry.traces=false`. They were not
captured from a live session. Token counts are made up; the ids are fake.

`grok_traces.json` holds Grok Build internal spans (the pipeline sent when
`GROK_INTERNAL_OTLP_TRACES_ENDPOINT` points at sdf). sdf summarizes them as tool `grok`.
Its span names and attribute keys follow what grok 1.0.92 sends: one `agent.prompt` trace with
four model requests and three `tool.execution` calls, a `session` teardown
trace, and one parentless `sampling.stream_decode` span. It was not captured
from a live session: timestamps and token counts are made up, the ids are
fake, and there is no prompt text, path, or credential.

`grok2_logs.json` and `grok2_metrics.json` are the one sample that comes from
a real run: the logs and metrics of a Grok Build 2.0.13 (`unified` line,
Cursor login) `grok -p` session on 2026-12-07, run with `GROK_EXTERNAL_OTEL=1`
and exported to sdf (service `grok-cli`, scope `ai.xai.grok_code`, resource
`grok_code.release_line` / `grok_code.release_channel` = `unified`,
`service.version` `2.0.13 (c886b8920efa, public 1.0.104)`, no cost fields,
`grok_code.auth` without `session.id`, `permission_mode=always_approve`). Names,
attributes, values, and timestamps are as captured. Only the session, prompt,
tool call, service instance, and `user.id` values were replaced, the prompt and
response text were never exported, and `sdf.fixture=sample` was added to each
resource. The run's `grok_code.startup.subtimer_duration` points and three
other short-lived sessions were left out. The raw `eventName` spelling on the
wire was not kept in the capture, so the logs carry the full event name. There
is no 2.x span sample: no internal span reached sdf on 2.0.13, so the span
tests in `internal/summary/grok2_test.go` build spans in code from the names
in the 2.0.13 binary, and are not captures.
