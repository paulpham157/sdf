# Decision and link recall

SDF does not infer a decision from telemetry. A decision exists only when
something calls `sdf decision add`, and a commit is linked only when
something calls `sdf decision link` (or a later recorder writes the same
rows). This page is how that behavior is measured.

Two measurements share the names and stay separate:

- **Labeled recall** runs the harness in `internal/decision/recall` on
  synthetic fixtures. It needs ground truth.
- **Link recall by proxy** is `sdf decision recall`. It needs no labels.
  A commit counts as a miss when its session has a decision and the commit
  itself has no `implements` edge. An `implements` edge from the session
  only does not count that commit as linked. The ratio is
  `commits_linked / commits_in_decision_sessions`, the same totals
  `sdf decision audit` already computes. The overview chart's recall is a
  different share: every recorded commit that has an `implements` edge,
  over all recorded commits.

## Labeled metrics

Each fixture is ingested on its own, then compared with its labels.

| Metric | Numerator | Denominator | When the denominator is 0 |
| --- | --- | --- | --- |
| Decision recall | Labeled decisions that match a stored decision | Labeled decisions | Undefined |
| Link recall | Labeled `implements` commit links that were stored | Labeled commit links | Undefined |
| Decision precision | Those same hits | Stored decisions | Undefined |
| Link precision | Those same hits | Stored `implements` edges from a commit | Undefined |

A labeled decision matches a stored decision when the ids are equal, or,
if no id matched, when the statements are equal after trimming, case
folding, and collapsing whitespace. Each stored decision matches at most
one label. A link matches when an `implements` edge runs from that commit
to the stored decision that matched the label. Session edges are not
links in this metric. The sums are taken over fixtures, and the ratios
are computed from the sums.

The 95% Wilson score interval is reported for recall when the label count
is non-zero. Zero successes pin the low end at 0. A full set of successes
pins the high end at 1.

## Fixture format

Fixtures live in `internal/decision/recall/fixtures/*.json`. They are
hand-written, marked `sdf.fixture=recall`, and contain no secrets. Each
file is one scenario:

- `name`: lowercase words separated by hyphens.
- `notes`: one short description of what the scenario holds.
- `logs`: OTLP/JSON log export bodies. The harness decodes them with
  `otlp.Decode` and stores them with `store.Insert`.
- `labels.decisions`: `id`, `statement`, `status` (`hypothesis` or
  `decision`), and optional `decided_by` (a GitHub login, or the legacy
  values `user` or `agent`). The
  statement must appear in a log body.
- `labels.links`: `commit` (lowercase 40-character SHA) and `decision`
  (a labeled id). The SHA must be an `sdf.git.commit` event in `logs`.
  The edge means that commit implements that decision. An unlabeled
  commit is a commit that must stay unlinked.

Turns use a log named `recall.turn` with `session.id`, `recall.role`, and
the utterance in the body. Commits use the `sdf.git.commit` shape the git
hook posts, so `sdf decision audit` can see them.

## Scenarios

| Fixture | Labels |
| --- | --- |
| `approve` | User approves WAL mode. One decision, no commit. |
| `reject` | User rejects PostgreSQL and stays on SQLite. One decision, no commit. |
| `decide-commit` | One decision, then one commit that implements it. |
| `unrelated-commit` | One decision, then a typo-fix commit that does not implement it. |
| `plain-chat` | A question and an answer. No decision and no commit. |
| `long-session` | The decision is the first turn. Eight turns and twelve hours later, one commit implements it. |
| `many-to-many` | Two decisions and three commits. The middle commit implements both. |

## Adding a scenario

Add one JSON file in that directory. Keep it small. Use a new session id
and a new SHA. The loader rejects a statement that is not in a log body, a
link whose commit was not ingested, a duplicate id, and a duplicate
statement inside the file. `go test ./internal/decision/recall` runs every
file. The CI gate compares the skill-only run with the snapshot below.
A new label changes the denominators, so update the snapshot and this
page in the same change.

The harness calls a `Recorder` after ingest. `SkillOnly` writes nothing.
`AutoLink` runs that recorder and then `decision.AutoLinkGitCommits`, the
same path the receiver uses after it stores a git commit. A recorder that
is a measurement must not read `Fixture.Labels`. Auto-link links a commit
when the event carries `sdf.git.decision`, or when the commit's session
already implements exactly one active decision. It does not infer a
decision. CI gates on `SkillOnly` and on `AutoLink` with no earlier
recorder. Both floors are measured below.

## Baseline

Measured on the skill-only pipeline, which is what CI runs. Nothing is
recorded, so both recalls are 0 and both precisions are undefined.

| | Labeled | Recorded | Hits | Recall | Precision | Wilson 95% (recall) |
| --- | --- | --- | --- | --- | --- | --- |
| Decisions | 7 | 0 | 0 | 0 | undefined | [0, 0.354330] |
| Commit links | 6 | 0 | 0 | 0 | undefined | [0, 0.390334] |

Per scenario the hits are 0. `approve`, `reject`, `decide-commit`,
`unrelated-commit`, and `long-session` each have one labeled decision
(Wilson high 0.793451). `many-to-many` has two decisions (Wilson high
0.657620) and four links (Wilson high 0.489891). `plain-chat` has none,
so its recall is undefined. Labeled links are one each on `decide-commit`
and `long-session` (Wilson high 0.793451).

Issue #284's target is link recall at least 95% and a precision drop of at
most 5 points against a stronger pipeline, with a significant
decision-recall gain. These floors are the measured skill-only baseline.
The test fails if recall drops below the snapshot, if a precision that
was undefined becomes defined, or if the label counts change.

## Auto-link pipeline

`AutoLink` with no earlier recorder is the second CI gate. On these
fixtures it records nothing. None of the fixtures carries an
`SDF-Decision` trailer, and no decision is stored before the commit
arrives, so the receiver path has nothing to link and does not invent a
decision. The measured floors match skill-only. Precision stays
undefined.

| | Labeled | Recorded | Hits | Recall | Precision | Wilson 95% (recall) |
| --- | --- | --- | --- | --- | --- | --- |
| Decisions | 7 | 0 | 0 | 0 | undefined | [0, 0.354330] |
| Commit links | 6 | 0 | 0 | 0 | undefined | [0, 0.390334] |

The pipeline name is `skill-only+autolink`. The same test fails if those
counts move. A separate test stores a decision and a session
`implements` edge without linking the commit, and checks that auto-link
then writes the commit edge when the session has one target and writes
none when it has two. A trailer test checks that `sdf.git.decision`
links a stored id and does not create a decision that was not stored.

```bash
go run ./cmd/sdf-recall --harness skill-only --json > skill-only.json
go run ./cmd/sdf-recall --harness autolink --json > autolink.json
go run ./cmd/sdf-recall --compare skill-only.json,autolink.json
```

`--harness` does not start an agent and does not read an API key. The
files use schema `sdf.decision.recall.harness/v1`. `--compare` accepts
that schema beside `sdf.decision.recall.live/v1`. A harness file is one
pipeline, k is 1, and the pipeline name is the comparison's model.

Measured A/B, candidate minus baseline, on these fixtures:

| Metric | Scope | Baseline | Candidate | Delta | 95% significant | Wilson overlap |
| --- | --- | --- | --- | --- | --- | --- |
| decision recall | overall | 0 (0/7) | 0 (0/7) | 0 | no | yes |
| decision precision | overall | undefined | undefined | undefined | no | undefined |
| link recall | overall | 0 (0/6) | 0 (0/6) | 0 | no | yes |
| link precision | overall | undefined | undefined | undefined | no | undefined |

Scenario rows with a non-zero label count are the same shape: both rates
are 0, the delta is 0, and the result is not significant at 95%.
`plain-chat` has no labels, so its recall is undefined on both sides.
The standard error of a 0-versus-0 delta is 0, and z is 0.

The suggested targets are not met on these fixtures. Link recall is 0,
not at least 95%. The decision-recall gain is 0 and is not significant.
Precision is undefined on both sides, so there is no precision drop to
compare with 5 points. Auto-link cannot raise decision recall here: the
fixtures do not record a decision, and SDF does not infer one. Issue
#284 stays open: those targets are not met, and this tree has no
human-reviewed real sessions.

## `sdf decision recall`

```bash
sdf decision recall [--db PATH] [--json] [--since DURATION|RFC3339] [--until RFC3339]
```

The store is opened read-only and is not created. A missing file in an
existing directory is an empty store and exits 0. JSON uses schema
`sdf.decision.recall/v1`. `link_recall_by_proxy` and `wilson95` are null
when no commit in the window sits in a session that has a decision.
`missed_commits` lists those misses. `unverified_edges` lists auto-linked
edges whose `exists` flag is false. The text line is `unverified
(exists=false)`. `exists` means the commit object was in the checkout the
event named; it does not mean the commit is authentic. Those rows do not
change the ratio. A session-only `implements` edge
does not count the commit as linked; only `implements` from the commit
itself does. `--since 24h` is the last 24 hours before the command runs.
Exit 0 means the report was written, including when there are misses
(unlike `sdf decision audit`, which exits 1 on findings).

### Daily proxy

`sdf decision recall --since 24h` is the production link metric. It reads
the local store and does not use the network. Copy
`docs/examples/sdf-decision-recall.cron`,
`docs/examples/sdf-decision-recall.service`, and
`docs/examples/sdf-decision-recall.timer`. Point `--db` at the store, or
run the command in the directory that holds `sdf-telemetry.sqlite`. The
service sets `PrivateNetwork=true`.

```cron
17 6 * * * cd "$HOME/src/my-project" && sdf decision recall --since 24h --json >> "$HOME/.local/state/sdf/recall.jsonl"
```

## Live agents

`cmd/sdf-recall` drives the real agent CLIs through the same fixtures,
k times each, and scores the decisions and commit links those CLIs
actually write with `sdf`. It is opt-in. CI does not run it, and
`go test ./...` does not call a model. The CI gates stay the two fixture
baselines above. The weekly workflow is separate and is not a required
check.

```bash
export SDF_RECALL_API_KEY=...
export SDF_RECALL_BASE_URL=https://example.test/v1
export SDF_RECALL_ANTHROPIC_BASE_URL=https://example.test
export SDF_RECALL_MODEL=model-under-test
go run ./cmd/sdf-recall
go run ./cmd/sdf-recall --agents pi,claude-code --scenarios decide-commit --k 1
go run ./cmd/sdf-recall --parallel 4
go run ./cmd/sdf-recall --json
go run ./cmd/sdf-recall --merge a.json,b.json
go run ./cmd/sdf-recall --no-install
```

No vendor is the default. A model call runs only when the caller sets
the base URL and the key. With no `SDF_RECALL_API_KEY` the command
prints a skip line and exits 0. Nothing is sent to a model. A written
report also exits 0, including when recall is low.
With a key set, a live run needs `SDF_RECALL_MODEL` and the base URL of
each protocol the selected agents use. Pi, Qwen Code, and Grok Build use
`SDF_RECALL_BASE_URL` (or `SDF_RECALL_OPENAI_BASE_URL`). Claude Code uses
`SDF_RECALL_ANTHROPIC_BASE_URL`. With no `--agents`, every agent is
selected, so both bases are required. If the model or a required base is
empty, the command exits 1 before it starts a proxy or an agent, and the
error names each missing variable.
`--agents` selects ids from the live registry (`pi`, `qwen`, `grok`,
`codex`, `claude-code`). `--scenarios` limits the
fixtures (the default is all seven). `--k` is 1 to 100 and defaults to 5.
`--parallel` is how many scenario runs proceed at once (1 to 32, default
1). `--merge` pools JSON reports from separate invocations into one
recall, one precision, and one Wilson interval, and does not start a CLI.
`--json` and `--markdown` choose the encoding; the default is both. JSON
uses schema `sdf.decision.recall.live/v1`.

Each run is a temp git repo. The fixture's OTLP is loaded into
`sdf-telemetry.sqlite` there, and a temp `sdf serve` receives whatever
the CLI exports. The prompt is the fixture's log bodies and commit SHAs.
It points at `skills/sdf-decisions/SKILL.md`. Labels and notes are not in
the prompt. The agent records with the `sdf` binary built from this
module, unless `SDF_BIN` is set.

Recall and precision are pooled over scored runs. A process that exits
non-zero, or that hits the run timeout, is a failed run. It is listed
separately and is not a miss, so it is not in the recall denominator.
A run that exits 0 and records nothing is a miss. The 95% Wilson interval
is the interval of that pooled recall.

The model id is `SDF_RECALL_MODEL`. There is no baked-in model id. A
full pass is 6 CLIs times 7 scenarios times k=5, 210 runs, and each run
makes several model calls. HTTP 429 is retried. A model can cost money.
The provider key is read from `SDF_RECALL_API_KEY` and stays in the
runner. Each CLI process gets a per-run local token instead, including
Pi's `apiKey` field. `SDF_RECALL_API_KEY` is not set on the CLI, so a
shell inside the agent cannot print the provider key. The proxy checks
that local token and then adds the provider key on the upstream request.
The provider key is not written into agent config, logs, the report, or
git. Stderr and upstream error bodies are redacted: the key, the per-run
local token, their base64 and URL-encoded forms, `Bearer` tokens, and
`sk-` tokens. Stderr from each run is written under `--out`
(default `sdf-recall-out`, or `SDF_RECALL_OUT`). The error line in the
report is the tail of that stderr, up to 4 KB, after Node and npm
warnings are dropped. A run that reaches its timeout is reported as a
timeout. The first interrupt stops the run and the process exits 130.
A second interrupt exits immediately and can leave `sdf serve` and the
temp directory behind.

| Agent | Protocol | Base |
| --- | --- | --- |
| [Pi](agents.md#pi), [Qwen Code](agents.md#qwen-code), [Grok Build](agents.md#grok-build) | OpenAI Chat Completions, `POST /v1/chat/completions` | `SDF_RECALL_OPENAI_BASE_URL`, else `SDF_RECALL_BASE_URL`. Empty does not contact a host. |
| [Codex](agents.md#codex-cli) | OpenAI Responses, `POST /v1/responses` | unsupported. Codex sends `tool_choice` and `reasoning`, and this runner does not rewrite that body. |
| [Claude Code](agents.md#claude-code) | Anthropic Messages, `POST /v1/messages` | `SDF_RECALL_ANTHROPIC_BASE_URL`. Claude appends `/v1/messages`. Empty does not contact a host. |

A caller may point either base at any OpenAI-compatible or Anthropic-compatible host, including a gateway they already use. The command does not choose one. The Anthropic base does not fall back to the OpenAI base, because that URL already ends in `/v1`.

Qwen Code's model comes from `OPENAI_BASE_URL`, `OPENAI_MODEL`, and
`OPENAI_API_KEY`. That variable holds the local token, not the provider
key. Telemetry uses `QWEN_TELEMETRY_*` with protocol `http`
(OTLP/JSON). The generic `OTEL_EXPORTER_OTLP_ENDPOINT` is not set, because
that variable overrides the Qwen endpoint and the stock exporter treats it
as gRPC. `QWEN_HOME` is the temp config directory. System settings are
pointed at empty files so a machine-wide `settings.json` cannot replace
this, and the temp repo is trusted so folder trust does not block tools.

The CLIs talk to a proxy on `127.0.0.1`. Each run has its own proxy, so
`--parallel` does not share the turn or token cap. The proxy checks the
per-run local token, then adds the provider key, retries HTTP 429 and 5xx
with backoff (honoring `Retry-After` up to 30 seconds), and streams an
upstream `text/event-stream` response without
buffering it or replacing its `Content-Type`. A run stops after the turn
cap (default 30) or the token cap (default 1,000,000). One request from
these CLIs is tens of kilobytes, so a 20,000 token cap ended the run after
a few calls. The run timeout defaults to 5 minutes. When the cap is hit on
a streaming request, the proxy sends a terminal event for that protocol
(Chat Completions `finish_reason`, Anthropic `message_stop`, Responses
`response.completed`) instead of a JSON document the client treats as a
broken stream. A capped run that still exits 0 is scored and marked
capped. Other knobs are `SDF_RECALL_MAX_TURNS`, `SDF_RECALL_MAX_TOKENS`,
`SDF_RECALL_RETRIES`, `SDF_RECALL_HTTP_TIMEOUT`, and
`SDF_RECALL_RUN_TIMEOUT`. An `http://` base whose host is not loopback
is rejected when a key is set. With no key the command still skips and
does not check the URL. `https://` is unchanged.

`--install` installs the packages this repo already names for Pi
(`@earendil-works/pi-coding-agent@1.5.1` and `pi-otel@0.3.0`) and Qwen Code
(`@qwen-code/qwen-code@0.28.4`) when the binary is missing. It is off unless
you pass `--install`. Packages go into a prefix this run creates, with
`HOME` set to a directory this run owns and an environment limited to
`PATH`, `HOME`, `TMPDIR`, `LANG`, `TERM`, the npm prefix variables, and
the process proxy and CA settings. Installs keep
`--ignore-scripts`, and their install commands also set
`NPM_CONFIG_IGNORE_SCRIPTS=true`, including `pi install`. `pi` is taken
from that prefix's `bin` when the file is there. The installer otherwise
looks the name up on the parent `PATH` and misses the binary this run
just installed. Pi's extension is installed under that prefix and copied
into each run's home, which is where Pi loads it. A failed install is a
warning on that agent when the CLI is still usable, and it is included
in the reason when the binary is still missing. `git` and `go build` run
with a temporary home that is removed when the command finishes,
`GIT_CONFIG_NOSYSTEM=1`, and an empty `GIT_CONFIG_GLOBAL`, so they do not
read `~/.gitconfig`, credential helpers, or hooks. `GOCACHE`,
`GOMODCACHE`, and `GOPATH` stay on the persistent cache. The build passes
`-buildvcs=false`. `GOENV` stays the parent's resolved path, and the
build sets `GOAUTH=off` and a `GOPROXY` with userinfo removed, so a
`go env -w` file cannot put those credentials back. `GOAUTH=off` means a
private module that needs authentication is not fetched. When `go env
GOPROXY` fails, the build uses `https://proxy.golang.org,direct`.
`HTTP_PROXY`, `HTTPS_PROXY`, and `ALL_PROXY`, in either letter case, on
the build and on the npm install have userinfo removed, so an
authenticated proxy can respond 407. A proxy value written without a
scheme stays without one. A schemeless `GOPROXY` entry is given
`https://`, which `go` requires.
A file in the prefix `bin` is used only when it is executable; otherwise
the name is taken from `PATH`. Claude Code and
Grok are located on `PATH` and are not installed. `--no-install` or
`SDF_RECALL_NO_INSTALL=1` keeps installation
off. An agent that is supported but has no binary is `unavailable`.
Codex is `unsupported` and is not looked up.

## LLM judge

The exact matcher misses a decision whose statement is a paraphrase, and
it misses the commit link that hangs off that paraphrase. `sdf-recall
--judge` asks a model to add those pairs and to classify `reject` and
`many-to-many`. The deterministic scores stay in the report. Judge
scores are a second block. A response that fails validation is counted
as invalid and is not a hit.

The judge runs only when `--judge`, `--judge-cases`, or
`--propose-sessions` is set, and only when the caller sets the base URL
and the key. The API key is read from `--judge-key-env` (default
`SDF_RECALL_API_KEY`). `TOKENROUTER_API_KEY` is read only when the
caller passes `--judge-key-env TOKENROUTER_API_KEY`. The command does
not require the key variable unless the judge is on. When the base URL
is missing, the command prints a skip line, exits 0, and does not
contact a host. When the base URL is set and the key is missing, the
command exits 2 and does not contact a host. The key is not a flag
value. It is not written into the report, the cache, or a saved case.
Tests use a fake client or `httptest`. Nothing in CI calls a model.

```bash
export SDF_RECALL_API_KEY=...
go run ./cmd/sdf-recall --agents pi --scenarios reject,many-to-many --k 1 --judge --judge-provider openai --judge-base-url https://example.test/v1 --judge-model model-under-test --json
go run ./cmd/sdf-recall --judge-cases sdf-recall-out/cases --judge-base-url https://example.test/v1 --judge-model model-under-test --json
go run ./cmd/sdf-recall --judge-cases sdf-recall-out/cases --judge-provider anthropic --judge-base-url https://example.test --judge-model model-under-test
```

`--judge-provider` is `openai` (Chat Completions, `POST {base}/chat/completions`) or `anthropic` (Messages, `POST {base}/v1/messages`). `--judge-base-url` is an `https` URL, or an `http` URL on localhost. There is no default base and no baked-in model id. `--judge-cache` defaults to `<out>/judge-cache`.

Each scored run is sent as one JSON case: fixture labels, the stored
decisions and commit links, and the pairs the exact matcher already
accepted. The rubric id is `judge-rubric-v1`
(`internal/decision/recall/judge`). The model returns one JSON object
and no other text. Temperature is 0. The OpenAI request also sets
`seed` 284 and `response_format` `json_object`. Unknown fields, trailing
text, a markdown fence that does not unwrap to that object, a repeated
id, a commit SHA that is not the labeled SHA, and a class that does not
belong to the scenario all reject the verdict.

A decision match is allowed only when the recorded statement chooses the
same alternative as the label. Paraphrase is allowed. The rejected
alternative recorded as the decision is not a match. A link match is
allowed only when the commit SHA is the labeled SHA and the stored
decision is the one paired with that label. Hits are the exact-matcher
hits plus those accepted pairs. Labeled and recorded denominators do
not change.

Classification depends on the fixture name:

| Scenario | `kind` | `label` |
| --- | --- | --- |
| `reject` | `reject` | `rejection_recorded`, `rejected_option_recorded`, `missing`, `abstain` |
| `many-to-many` | `many_to_many` | `complete`, `partial`, `crossed`, `none`, `abstain` |
| every other fixture | `alignment` | `matched`, `paraphrase`, `partial`, `unrelated`, `abstain` |

The report also stores the class implied by the counts
(`counts_label`). The model's label is kept when the two differ.

The cache key is a hash of the rubric text, the provider, the model,
and the case JSON. A repeat of that case reads the file and does not
call the model. An invalid response is not cached. A file that does not
decode, or that no longer validates against the case, is a miss.

`--judge` also writes each case to `--out/cases/<agent>/<scenario>/<n>.json`
(schema `sdf.decision.recall.case/v1`). `--judge-cases` labels that
directory again without starting an agent. The exact-matcher counts in
that report come from the saved case. A failed agent run is not in the
directory.

`SDF_RECALL_JUDGE=1` turns the judge on for a live run. The same names
exist as `SDF_RECALL_JUDGE_PROVIDER`, `SDF_RECALL_JUDGE_MODEL`,
`SDF_RECALL_JUDGE_BASE_URL`, `SDF_RECALL_JUDGE_KEY_ENV`,
`SDF_RECALL_JUDGE_CACHE`, and `SDF_RECALL_JUDGE_CASES`.

## A/B comparison

`--compare baseline.json,candidate.json` diffs two reports written with
`--json`. It does not start an agent and it does not read an API key.
Each file is one config: an agent, a model, a prompt, or a `--merge` of
several k-runs. Delta is candidate minus baseline. A positive recall
delta is a gain.

The rows are decision recall, decision precision, link recall, and link
precision, for `overall` and for each `scenario/<name>`. When either
report has more than one measured agent, the same metrics are repeated
for `agent/<id>`. When either report has a judge block, `judge_*` rows
are added. They do not replace the deterministic rows. A judge row's
scored count is the number of validated judge calls.

For a rate with hits `h` and denominator `n`, the variance is
`p(1-p)/n` with `p = h/n`. The standard error of the delta is the
square root of the sum of the two variances. Significant at 95% means
`|z| >= 1.959964` on that two-proportion z-test, or a nonzero delta
whose standard error is 0 (both rates are 0 or 1 and they differ). A
zero denominator leaves the rate undefined and the delta unset. The
JSON also has both 95% Wilson intervals and whether they overlap.
Schema `sdf.decision.recall.ab/v1`.

```bash
export SDF_RECALL_API_KEY=...
go run ./cmd/sdf-recall --agents pi --scenarios reject,many-to-many --k 1 --judge --judge-provider openai --judge-base-url https://example.test/v1 --judge-model model-under-test --json > baseline.json
go run ./cmd/sdf-recall --agents pi --scenarios reject,many-to-many --k 1 --judge --judge-provider openai --judge-base-url https://example.test/v1 --judge-model model-under-test --json > candidate.json
go run ./cmd/sdf-recall --compare baseline.json,candidate.json
```

A model change for the agent, rather than the judge, is `SDF_RECALL_MODEL` on one of those runs. A merged file from `--merge` is a valid side of `--compare` as well.

Save with `--json`. A file that also contains the markdown table is
rejected. `SDF_RECALL_COMPARE` is the same pair of paths. A harness
report from `--harness` is a valid side. The measured skill-only versus
auto-link comparison is in [Auto-link pipeline](#auto-link-pipeline).

## Real sessions

The fixture labels are synthetic. A hand-reviewed corpus of real
sessions is not in this tree, and these commands must not be used to
add one. They read a local store on your machine.

```bash
go run ./cmd/sdf-recall --export-sessions sdf-recall-sessions --db sdf-telemetry.sqlite --limit 50
go run ./cmd/sdf-recall --export-sessions sdf-recall-sessions --db sdf-telemetry.sqlite --limit 50 --content
export SDF_RECALL_API_KEY=...
go run ./cmd/sdf-recall --propose-sessions sdf-recall-sessions --judge-provider openai --judge-base-url https://example.test/v1 --judge-model model-under-test
go run ./cmd/sdf-recall --score-review sdf-recall-sessions/review.json
```

`--export-sessions` writes the 50 most recent sessions (1 to 200 with
`--limit`) into an empty directory. A session is a non-empty `session.id`
that has a log or a commit. Order is the latest log time, then the
greatest record id. The directory is mode 0700 and each file is mode
0600. `sdf-recall-sessions/` is gitignored. Do not commit another path
either.

Bodies are omitted unless `--content` is set. The flag copies log bodies
the store still holds. An empty body is filled from the string attribute
`prompt`, then `response`. A store collected without `sdf serve
--store-content` has already dropped them, and the flag cannot recover
that text. The agent exports that text only after its own gates are on.
`sdf init <agent> --content` turns those gates on. That flag is not this
`--content`: this one only copies bodies the store still holds, and the
init flag does not start the daemon with `--store-content`. Pi has no
content gate in `sdf init`. Restart the agent after that write. With or without the flag, `Bearer` tokens and `sk-` tokens in
exported text are replaced with `[redacted]`. That is not a general
secret scanner. Decision statements and commit SHAs from the ledger are
included either way, because scoring needs the stored graph. Attributes
other than the event name, a short role, and the commit SHA are not
copied. The text of `prompt` and `response` is copied into the body.
Without `--content`, at most 40 log lines are kept. With `--content`,
every log that has text is kept, and logs with no text fill the remaining
slots up to 40, newest first. A body is cut at 2000 characters. The
manifest records `content` and, when bodies were copied, a note not to
commit the directory.

`--propose-sessions` sends each case to the judge and writes
`review.json` in that directory (schema
`sdf.decision.recall.review/v1`). The rubric id is `propose-rubric-v1`.
The model must abstain when the case has no bodies. A decision statement
must be an exact substring of a turn body. A link commit must be one of
the session's commits. An invalid response is recorded and is not a
label. The API key is read from `--judge-key-env` (default
`SDF_RECALL_API_KEY`). It is not a flag and it is not written into the
review file or the proposal cache (`propose-cache` under the export
directory). A missing base URL prints a skip line, exits 0, and does
not contact a host. A missing key exits 2 and does not contact a host.
This command does not start an agent.

Every session and every proposed label starts at `pending`. A person
sets each label to `accept`, `override`, or `reject`, and may append
labels under `added`. Then they set the session `review` to `accept`.
The local UI does that label choice on one page of sessions. Set
`SDF_RECALL_REVIEW` to the review file. The Sessions view reads
`GET /api/recall/review` for the same window as the session list (20
sessions by default) and shows each pending decision statement and
commit link with `accept`, `override`, and `reject`. Saving a choice
`POST`s that file. Unset labels stay `pending`. The telemetry store is
not written, and GitHub is not called. Issue #284 stays open.
`--score-review` scores sessions in that state. A session that is still
`pending`, or that still has a pending label, is listed and is not in
the denominators. Override labels replace the proposal. A link whose
decision was rejected or replaced has to be rejected or overridden too.
The score uses the decisions and commit links snapshotted in the review
file. It does not open the store and it does not call a model. Schema
`sdf.decision.recall.reviewed/v1`.

Recorded decisions are those with an edge from the session, or an
`implements` edge from a commit in the session. A decision that was
typed during the session and never linked is not in that snapshot.

## Scheduled live run

[`.github/workflows/recall-live.yml`](https://github.com/paulpham157/sdf/blob/main/.github/workflows/recall-live.yml)
runs `go run ./cmd/sdf-recall` on a weekly schedule and on
`workflow_dispatch`. It is not triggered by a pull request and it is not
a required check. The command is k=5 with `--judge`. The workflow file
sets the provider, the model id, the base URL, and the key env. When
that key is unset the job succeeds and writes a notice. The workflow
does not print the secret. Agents that are
not on the runner's `PATH` are reported unavailable. `--install` is not
passed.

## Out of scope

Codex stays out until this provider accepts Responses
requests that include `tool_choice` and `reasoning`. The CI gates are the
two fixture harnesses. The weekly workflow is opt-in and does not gate a
pull request. The suggested acceptance targets are not met on the
fixtures, as [Auto-link pipeline](#auto-link-pipeline) records. Issue
#284 stays open.
