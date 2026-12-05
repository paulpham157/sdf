# Gaps

- Content encodings other than `identity` and `gzip` are rejected with
  HTTP 415. At most one non-identity coding is accepted, so `gzip, gzip`
  is 415. Gzip is inflated only up to the per-request body cap
  (8,000,000 bytes by default).
  The in-flight byte budget counts the body while it is buffered. Memory
  used after that body has been decoded into records is not part of the
  budget.
  The per-address connection key is the full remote IP. Rotating inside
  an IPv6 /64 gets a new bucket. `X-Forwarded-For` is not read, so behind
  a proxy the key is the proxy.
  Chunked HTTP and `Content-Length` are both accepted, and gRPC is a
  separate listener on port 4317. gRPC gzip uses the standard compressor.
  Without a token, any local process can open gRPC streams and hold a
  full body reservation on each one until `--read-timeout`. On loopback
  every client shares one address, so no per-address cap is a fair split
  between them, and those reservations can fill the gRPC share. Set a
  token. With a token, an unauthenticated client reserves nothing.
  Shutdown gives gRPC about 6 seconds: 2 seconds to finish, then streams
  still reading are cancelled and a commit already in progress gets
  another 2 seconds to write its status, and then the connection is
  closed. A commit still running after that wait can be stored while the
  client sees the connection close and retries, which can insert the same
  export again.
- Codex's published config reference does not catalog events or metrics. The
  Codex lists in [docs/agents.md](../docs/agents.md) can drift from a newer CLI. The Claude list follows
  the monitoring doc, which is versioned by Claude Code release in places
  (several attributes require a stated minimum version).
- Codex has no documented product span schema. The default tree is an
  allowlist from the spans observed on Codex 0.167.0 (`run_turn`,
  `exec_command`, `codex.sampling`, `codex.tool_blocking`, and
  `unified_exec.exec_command`), not a promise that those names stay stable.
  The OpenCode and Pi names in the default tree are the ones observed on
  `@opencode/cli` 2.2.6 and `pi-otel` 0.3.0 with `PI_OTEL_SPAN_NAMING=genai`.
  `--all-spans` shows the rest.
- Codex session metrics are not emitted for a model id that contains `:`.
  That includes OpenRouter `:free` slugs. No config alias was found that
  changes only the metric tag. Process metrics can still arrive, and the
  summary falls back to logs and spans for tokens and duration.
- Records with no session id are attached by trace id, span id, or a
  timestamp that sits inside exactly one session of the same tool. The rest
  are unattributed. Two overlapping sessions leave an ambiguous record
  unattributed. OpenCode process logs and startup spans are not attached by
  timestamp; they have no session id and are not a session catalog. Pi
  metrics have no session id and use that time window. Pi logs are attached
  by `pi.session.id`.
- OpenCode v2.2.6 exports no OTLP metrics. Its logs are process events. The
  summary says so on the `missing` lines instead of claiming the session
  exported nothing.
- Pi has no built-in OTLP exporter. `pi-otel` logs only session start and
  end, and only when `PI_OTEL_LOGS=1`. The summary keeps those two events
  and names that limit. Metrics stay unattributed when they do not fall
  inside exactly one Pi session.
- Grok Build's external stream exports no traces. Startup metrics
  (`grok_code.startup.*`) in the 2026-11-23 capture had no `session.id` and
  stay unattributed. The working directory and the internal spans are
  covered below.
- GitHub Copilot CLI has no log signal; its lifecycle events
  (`github.copilot.session.shutdown` with `total_premium_requests`,
  exceptions, hooks) are span events, which sdf does not store. Its metrics
  carry no session id. It reports AI units and a billing multiplier, not
  USD, and sdf deliberately does not price its tokens, so both cost fields
  are unknown. The mapping and the `copilot_*.json` samples come from
  the docs and `copilot help monitoring` (1.0.114), not a live session.
- Retried delta exports can be double-counted. Cumulative series use the
  latest point of each process run and add the runs up (see
  [docs/summary.md](../docs/summary.md)). That is still wrong in these cases:
  - Two processes exporting the same series at once with the same start
    time are read as one run, so the total is whichever reported last
    instead of the sum. The resource does not separate them, because runs
    with a start time are keyed by start time alone.
  - Without a start time, two processes with the same resource interleave
    and their drops read as resets, which over-counts.
  - Without a start time, a new run whose first value is not lower than the
    last value of the run before is not seen as a reset, which
    under-counts (100, then a restart that first reports 150, is 150, not
    250).
  - A cumulative UpDownCounter without a start time that goes down reads as
    a reset.
- Codex `response.completed` and OpenCode `SessionStep.attempt` counts are
  per request and are summed (issues #204 and #200), as described in
  [docs/summary.md](../docs/summary.md).
  Claude Code and Grok Build `api_request` logs stored twice count once
  (issue #214). The key is every id and timestamp the log carries plus its
  counts and cost; no real duplicated capture has been checked. A
  re-sent log whose attributes or log time differ from the first copy is
  still counted twice, and a log with no `event.timestamp` and no log time
  is never de-duplicated.
  Copilot CLI spans stored twice (same trace and span id) and Gemini CLI
  `gemini_cli.api_response` logs stored twice (same session, log time,
  body, and every attribute) count once (issue #248). A re-sent Gemini log
  that differs from the first copy in any attribute is still counted twice.
  Tool calls from a re-sent export are listed once (issue #258): spans by
  trace and span id, tool logs only as exact copies. A tool span without
  both ids, or a re-sent tool log that differs from the first copy, is
  still listed twice. Qwen Code `api_response` and `tool_call` logs and
  `llm_request` and `tool` spans follow the same rules (issue #261).
  Pi per-turn input and output are summed, and that sum is not added to
  `gen_ai.client.token.usage`.
- The agent-reported cost is whatever the tool put on the wire (Claude USD,
  Codex micro-USD or `usage.estimated_usd`, Pi `pi.cost.usd`). It is not an
  invoice. OpenCode does not emit one. `computed_cost_usd` is the bundled
  or refreshed OpenRouter token price for the same de-duplicated counts.
  It is not an invoice either: override conditions other than
  `min_prompt_tokens` are refused, a session total at or above a
  `min_prompt_tokens` threshold is unknown unless per-request counts exist
  (Claude Code and Grok Build `api_request` logs, including when those logs'
  totals match a preferred usage metric, and Codex `response.completed`
  logs). A Codex `codex.turn.token_usage` point is one turn or more, each
  turn summed over its Responses calls, with no `turn.id` or
  `conversation.id`, and SDF keeps only the histogram `sum`, so a
  metric-only Codex session whose input total reaches 272000 on
  `openai/gpt-5.4` and similar rows stays unknown even when every call was
  below it (issue #222). Its `response.completed` logs, when they add up to
  exactly the metric totals, are priced per call instead; when they do not,
  it stays unknown,
  a missing component price is unknown (except that cache reads on an
  OpenRouter `:free` row whose prompt and completion are 0 are priced at 0,
  issue #243; a paid row such as `mistralai/mistral-nemo` with no
  `input_cache_read` stays unknown when cache reads are reported), and
  per-request or web-search fees
  are not added.
- Gemini CLI reports no cost, and `internal/pricing` has no rule for its
  token sources yet, so both cost fields are unknown for a Gemini CLI session.
  Its tool-call logs carry no call id, so a `tool_call` span and its log are
  not joined; tool calls come from the logs. The Gemini CLI mapping and the
  `gemini_*.json` samples come from the published docs and source, not from a
  live session.
- Content is dropped by default. Agents can send prompts, responses,
  messages, tool arguments and output, and error text: Qwen Code sends
  `function_args` and tool error text whatever `logPrompts` says, and a Qwen
  workspace or system settings file can turn `logPrompts` and
  `includeSensitiveSpanAttributes` back on over what `sdf init qwen` wrote;
  Copilot CLI puts messages on spans with `SPAN_ONLY` or `SPAN_AND_EVENT`;
  Gemini CLI with `logPrompts` and `telemetry.traces`; Claude Code and Grok
  CLI with `OTEL_LOG_*`. sdf drops that text from every agent before it is
  stored, whatever those settings say, and keeps it only under
  `sdf serve --store-content`. The rules, what is kept, and how to scrub a
  database written by an older sdf are in
  [content storage](../docs/receiver.md#content-storage). Limits: the rules are by
  key name, so content under a key they do not know (an agent's own
  attribute name) is stored; span events and metric exemplars are not
  stored at all.
- Qwen Code reports no cost, and `internal/pricing` has no rule for its
  token sources, so both cost fields are unknown. Its token totals include
  subagents and the background memory extractor. Its metrics carry no
  session id by default. Span events and the log-to-span bridge (used with
  HTTP when only a traces endpoint is set) are not modelled. Tokens come from
  per-response logs, which a resumed session (`qwen --resume`) does not
  reset. The `qwen-code.token.usage` fallback is a per-process cumulative
  counter: its points are placed by their own time, each process run
  (attributes, resource, start time) is added up (the same rule as
  [#191](https://github.com/paulpham157/sdf/pull/191)), and a point after
  the last session window, such as the flush at exit, goes to the session
  whose part in that run started latest (its first log or span no more than
  10 s before the run's start time, so a session resumed in a new process
  counts from when it resumed). From each run the session's share subtracts the run's latest point
  before the session's first one, wherever that point was attributed (an
  earlier session in that process, after `/clear`). With no such point the
  share is the whole run when no other Qwen session started in the run, and
  the tokens are unknown otherwise (not 0). Placement is by time, so a
  concurrent Qwen process's session that overlaps a point in time can take
  it, and a session of another process that started inside the run can
  make the fallback unknown. With `telemetry.metrics.includeSessionId` the
  points are the session's own and nothing is subtracted. The mapping and
  the `qwen_*.json` samples come from the v0.28.4 docs and source, not a
  live session.
- The git hook sends the commit SHA, checkout path, branch, and any
  `SDF-Decision` trailer values to the local receiver. It does not send
  the subject, the body, other trailers, or the diff. The `SDF-Session`
  trailer stays in the git object; `SDF-Decision` is also public once
  pushed, and the receiver persists only a `commit implements decision`
  edge, not the message. A GitHub squash merge keeps those trailers
  only when the squash commit message includes them. Husky, lefthook, and
  pre-commit are not edited; `core.hooksPath` is left as it was. The
  Claude Code (`CLAUDE_CODE_SESSION_ID`) and Qwen Code
  (`QWEN_CODE_SESSION_ID`) session ids the hook reads come from their docs
  and source, not a live commit; a hook installed by an older sdf does not
  read them, or send `SDF-Decision` values, until `sdf init --git-hooks` is
  run again.
- The pre-push decision check ([#286](https://github.com/paulpham157/sdf/issues/286))
  warns by default and never fails a push because SDF is unavailable, so it
  is a reminder, not enforcement: `git push --no-verify`, `SDF_PRE_PUSH=off`,
  a missing store, or pushing from a clone without the hooks skips it, and
  `block` is opt-in per repository. It judges only commits SDF recorded (a
  hook event or an `SDF-Decision` trailer); a commit made where the hooks did
  not run (Codex's read-only `.git`, a GitHub web edit, a clone without the
  hooks) is not judged. When the post-commit hook can reach the receiver, an
  `SDF-Decision` trailer or a session that already implements exactly one
  active decision also appends an `implements` edge, so `sdf decision audit`
  sees the link. Nothing adds the trailer automatically. If the hook could
  not post (receiver down, no token, older hook), pre-push still accepts the
  trailer locally, and audit will not until the edge exists. The check reads
  that one trailer from the commit message locally, the same way post-commit
  does, and file names of pushed commits only, never content
  ([#305](https://github.com/paulpham157/sdf/issues/305)). A path match warns
  and does not block, even with `sdf.prePush=block`; `sdf.prePushTouches off`
  silences it. Superseded globs are not inherited, globs are not removed,
  content and symbols are not read, and the overview charts still do not
  plot touch counts. A large or slow store can spend the 5 second budget
  before the warning is printed; the check then skips and the push
  continues, and the same skip happens when one git listing is larger
  than 32 MiB. A trailing `/` matches paths inside that directory, not a
  file of the same name, because the check sees file names only. The
  store path is fixed when the hook is installed (`--db`) or taken from
  `SDF_PRE_PUSH_DB`; without either the
  check is skipped with a note. A hook installed by an older sdf has no
  pre-push; run `sdf init --git-hooks --db PATH` again. Tested with real
  pushes to a local bare remote, not against a hosting service or from inside
  an agent.
- The overview charts ([#316](https://github.com/paulpham157/sdf/issues/316))
  reuse `sdf decision audit` for recall and unlinked gaps, and the
  snapshot's session starts for cost and session counts by UTC day. They
  do not list every audit finding, do not include `SDF-Decision` trailers
  in recall (those are not stored; see
  [#281](https://github.com/paulpham157/sdf/issues/281)), and do not plot
  path-touch warnings from the pre-push check
  ([#305](https://github.com/paulpham157/sdf/issues/305)).
  `GET /api/overview-charts`, `GET /api/summary`, and `GET /api/snapshot`
  read through a separate read-only connection and do not hold the
  writer's mutex
  ([#272](https://github.com/paulpham157/sdf/issues/272)). An in-memory
  store is still read through the writer. Summary and snapshot reuse one
  computed report while the records snapshot and the price catalog are
  unchanged
  ([#273](https://github.com/paulpham157/sdf/issues/273)). The snapshot
  is the `records_revision` generation, bumped once per insert and once
  per content scrub that rewrites a row, plus the greatest record id.
  The next request after either change reads the table again. The JSON
  is the full summary: the cumulative and reset limits in this document
  are unchanged. A write that does not go through `Store.Insert` or
  `Store.Scrub` and does not change the greatest record id (a raw
  `UPDATE` from outside sdf) is not a new snapshot, so a running server
  can keep the previous summary until the next insert or scrub. An older
  sdf binary's scrub has the same hole: it rewrites rows and leaves the
  greatest id unchanged, and it does not bump `records_revision`. A
  delete or prune of records has to bump that generation. Within one
  generation the cache treats the greater record id as the newer
  snapshot, so a lower max id after a delete looks older and does not
  replace the cached report.
- Decision and link recall against a live agent is not a pull-request
  check. The deterministic gates are two snapshots on the synthetic
  fixtures (`internal/decision/recall/fixtures`). Skill-only is decision
  recall 0/7 and link recall 0/6, precision undefined, because SDF does
  not infer a decision from telemetry. `AutoLink` runs
  `decision.AutoLinkGitCommits` on the same fixtures
  ([#323](https://github.com/paulpham157/sdf/pull/323)). Those fixtures
  have no `SDF-Decision` trailer and no stored decision, so the measured
  auto-link floors are the same 0/7 and 0/6. The A/B delta is 0 and is
  not significant at 95%. Issue #284's targets (link recall at least 95
  percent, a significant decision-recall gain, precision drop at most 5
  points) are not met on the fixtures. `go run ./cmd/sdf-recall` can
  drive the agent CLIs, and `--judge` / `--compare` add LLM labels and an
  A/B table. `--compare` also accepts the harness JSON from `--harness`.
  `--export-sessions`, `--propose-sessions`, and `--score-review` export
  up to 50 local sessions, ask the judge for labels, and score a file a
  person has accepted or overridden. Bodies are omitted unless
  `--content` is set. Real session text is not committed. A weekly
  Actions workflow runs the live command with the judge when the
  repository secret `TOKENROUTER_API_KEY` is set, and succeeds with a
  notice when it is not. That workflow is not part of PR CI. See
  [docs/recall.md](../docs/recall.md). `sdf decision recall --since 24h`
  is the daily unlabeled proxy and does not use the network. Issue #284
stays open.
- With a receiver token, a hook authenticates only when `SDF_OTLP_TOKEN` or
  `SDF_OTLP_TOKEN_FILE` is in the environment of the agent or `git` that
  runs it; an agent started from a desktop launcher or a GUI git client may
  not have it, and then the hook's post is rejected (401) and dropped. The
  git hook's wget fallback passes the header through a temporary wgetrc,
  which BusyBox wget does not read. `sdf init --write` does not add the
  exporter header to an agent's telemetry settings.
- No live capture is committed in this tree; the tests use the hand-written
  sample payloads (`tests/samples/grok_traces.json` follows the Grok Build
  1.0.92 span shapes but is not a capture). OpenCode and Pi behavior above is from the 2026-11-10
  checks of the named package versions, not from a fixture that was copied
  out of a live SQLite file.
- Grok Build's telemetry has no working directory. Its resource is a fixed
  set and `OTEL_RESOURCE_ATTRIBUTES` is ignored, so there is no env var to
  add one. The session hook from `sdf init grok --write` posts the hook's
  `workspaceRoot` instead, and the heuristic uses it. Without that hook a
  Grok session links to a commit only with `--repo PATH` and one commit in
  the time window (or a git hook or trailer). The hook path was checked
  against a live `grok` 1.0.92 on 2026-11-23. Grok Build spans come only
  from its internal, undocumented pipeline (`GROK_INTERNAL_OTLP_TRACES_ENDPOINT`
  with `GROK_INTERNAL_OTLP_HEADERS` replacing the xAI token). The span
  mapping follows grok 1.0.92 and can break on a newer release. Spans need a
  signed-in Grok with telemetry not disabled, still send `x-userid` and
  `x-teamid` headers, and put `user.id` / `team.id` on the resource, which
  sdf stores. Sources are in [docs/agents.md](../docs/agents.md#grok-build).
- A span tree deeper than 32 levels below a root is flattened from that
  depth on: deeper spans are leaves of the span at depth 32, in depth-first
  order, so their own parent links below that point are not shown as
  nesting (`flattened_descendants` counts them; see
  [docs/summary.md](../docs/summary.md#deep-span-trees)). The response stays linear
  in span count but is still large for a very deep session: about 16 MB of
  indented JSON for a 5500-level chain. A large report is encoded in memory
  before it is sent.
