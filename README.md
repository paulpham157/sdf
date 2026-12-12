<div align="center">

<img src="docs/images/logo.svg" width="320" alt="Software Decision Fabric">

# Software Decision Fabric

[![PR CI](https://github.com/paulpham157/sdf/actions/workflows/pr.yml/badge.svg)](https://github.com/paulpham157/sdf/actions/workflows/pr.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/paulpham157/sdf?logo=go)](go.mod)
[![License](https://img.shields.io/github/license/paulpham157/sdf)](LICENSE)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/paulpham157/sdf)

A local OpenTelemetry collector and decision ledger for coding agents.

[softwaredecisionfabric.tech](https://softwaredecisionfabric.tech/)

</div>

The distinctive figure is merged session cost. SDF links each
agent's OTLP traces to commits, and with `--github` to the pull
requests for those commits and whether they merged or were closed
without merging. Without `--github`, accepted stays unknown. That
figure is the computed cost of merged sessions, divided by how many
there are — not only token or session counts.

The decision layer records who decided (a GitHub login; the legacy words `user` and `agent` are still accepted, see [Decision records](docs/outcomes.md#decision-records)), why, and which
alternatives were considered, and links each decision to the sessions and
commits that implemented it. The Decisions graph shows the path taken,
paths not taken, blocked or conflicting points, and the cost of that
chapter's sessions.

SDF runs entirely on your machine: it listens on `127.0.0.1` and stores
data in SQLite. Prompt, response, tool, and error text is dropped before
storing unless you opt in with `--store-content`. You can collect this
information without sending telemetry to an outside SaaS. It does not
launch, route, or sandbox the agents; it only listens. The receiver needs
no API key or network connection.

[![SDF UI: the Decisions page, showing a chapter's decisions as a graph with chosen, not-taken, locked and conflicting paths, plus a timeline replay](docs/images/decisions-ui.png)](docs/images/decisions-ui.png)

## Features

- A local OTLP receiver (HTTP on `127.0.0.1:4318`, gRPC on
  `127.0.0.1:4317`) that stores traces, metrics, and logs in SQLite, plus
  a read-only UI at <http://127.0.0.1:4320/>, with overview charts for
  decision-link recall, unlinked commits and decisions, and cost or
  sessions by day
- Session summaries: duration, tokens, tool calls, and a computed cost
  (separate from any cost the agent reported). SDF does not estimate
  tokens or duration. A model with no published price is `unknown`, not
  zero
- Decision records you write down (`sdf decision add`, `link`, `list`,
  `graph`, `brief`, `check`, `retract`, `audit`, `scope`, `touches`, `pre-push`): who decided, alternatives,
  links to sessions and commits, and a read-only graph in the UI
- Prompt, response, tool, and error text is dropped before storing, for
  every agent, unless you opt in with `--store-content`
- Optional git hooks, commit and pull-request outcomes, and a local
  spend budget
- Optional hash-chained ledger. `sdf verify` checks the working tree.

## Quickstart

You need a supported coding agent already installed, and Go 1.26 or
newer.

```bash
go install github.com/paulpham157/sdf/cmd/sdf@main
sdf install
sdf start                 # background daemon (macOS/Linux)
# or: sdf serve           # foreground, same defaults
```

`sdf install` creates `~/.sdf/{bin,config,log,data}`, copies the binary to
`~/.sdf/bin/sdf`, and migrates known files from `~/.config/sdf`. It prints
PATH guidance and does not edit shell rc files. `sdf start` self-daemonizes
and writes rotating logs under `~/.sdf/log/`. Both `serve` and `start`
default the store to `~/.sdf/data/sdf-telemetry.sqlite`. The receiver
listens for OTLP/HTTP on `127.0.0.1:4318` and OTLP/gRPC on `127.0.0.1:4317`,
and serves the UI at <http://127.0.0.1:4320/>. In another terminal:

```bash
sdf init claude-code --write   # or codex, pi, qwen, grok
sdf init --check
```

Restart the agent so it reads the new settings, use it as usual, then
open <http://127.0.0.1:4320/> or run
`sdf summary --db ~/.sdf/data/sdf-telemetry.sqlite`. Without `--db`,
`sdf summary` reads `sdf-telemetry.sqlite` in the current directory, not
the file the daemon writes.

`go install` puts `sdf` in `$(go env GOPATH)/bin` (usually `~/go/bin`);
keep that directory on your `PATH`. If `sdf version` says `command not
found`, run `export PATH="$(go env GOPATH)/bin:$PATH"` and add that line
to your shell profile.

`@main` installs the current tip of the `main` branch, and `sdf version`
prints a pseudo-version. Do not use `@latest` for the steps above. The
only release tag is `v0.1.0`, which `@latest` resolves to, and it has no
`sdf install`, `start`, `stop`, `status`, `restart`, or `rollback`, no
`~/.sdf` layout, and no `sdf verify --decision`. On `v0.1.0`, `sdf install`
exits 2 with `unrecognized command "install"`. The prebuilt archives on
[GitHub Releases](https://github.com/paulpham157/sdf/releases/tag/v0.1.0)
are that same `v0.1.0` build. To build `main` from a clone instead (no C
compiler needed), see [Development setup](CONTRIBUTING.md#development-setup);
run `./sdf install` from the clone.

Without `--write`, `sdf init` only prints the exporter settings.

## Supported agents

The tools do not emit the same signals. A field the summary cannot find
is reported as not present. Computed cost comes from the token counts
the summary already derived. The price uses the official vendor rate when
that vendor publishes one rate, OpenRouter's cheapest-endpoint rate when
no first-party price exists, and is unknown when the vendor publishes
peak and off-peak rates or the sources disagree.

| Agent | Notes |
| --- | --- |
| Claude Code | Traces, logs, and metrics. Off until `CLAUDE_CODE_ENABLE_TELEMETRY=1`. |
| Codex CLI | Own `otel.*` config; does not read `OTEL_*`. |
| Qwen Code (`@qwen-code/qwen-code`) | Traces, logs, and metrics; gRPC on 4317 by default. `sdf init qwen` sets `logPrompts: false`. |
| Grok Build (`grok`) | xAI's official `grok` (not the community npm package `grok-dev`). External logs and metrics; internal traces when pointed here. sdf reports the session as `grok`. |
| Pi (`@earendil-works/pi-coding-agent`) | Not built in; uses the community `pi-otel` extension. |

What each tool exports, and how to point it at the receiver, is in
[docs/agents.md](docs/agents.md).

## Usage

`sdf install`, `sdf start` / `stop` / `status` / `restart`, `sdf serve`,
`sdf init`, `sdf summary`, `sdf decision`, `sdf audit`,
`sdf verify`, `sdf redact`, `sdf check`, `sdf prices refresh`, and
`sdf version`. What each one does, and the decision relations, are in
[Usage](CONTRIBUTING.md#usage). Every command prints its flags with
`--help` (or `sdf help <command>`). Authentication is off by default;
keep the binds on localhost.

## Decision recall

`sdf decision recall` reports unlabeled link recall from the local store.
It does not call a model. `--since 24h` is the daily proxy; a sample cron
line and a systemd user timer are in `docs/examples/`. Live runs, the LLM
judge, harness A/B, and real-session review are `go run ./cmd/sdf-recall`.
CI gates the fixture harness only. The weekly live workflow is opt-in and
is not a pull-request check. With no API key a live run does not call a
model. `--judge`, `--judge-cases`, and `--propose-sessions` read
`TOKENROUTER_API_KEY` (or `--judge-key-env`) only when that mode is on.
The key is not a flag.

```bash
export TOKENROUTER_API_KEY=...
go run ./cmd/sdf-recall --harness skill-only --json > skill-only.json
go run ./cmd/sdf-recall --harness autolink --json > autolink.json
go run ./cmd/sdf-recall --compare skill-only.json,autolink.json
go run ./cmd/sdf-recall --export-sessions sdf-recall-sessions --limit 50
```

`--judge-provider` is `openai` (default `https://api.tokenrouter.com/v1`)
or `anthropic` (default `https://api.tokenrouter.com`). `--judge-model`
defaults to `deepseek/deepseek-v4.1-flash-1017-free`. Judge scores are a
second block; they do not replace the exact-matcher scores. Flags,
the rubric, and the A/B table are in
[docs/recall.md](docs/recall.md).

## Configuration

`sdf serve` and `sdf start` default the store to
`~/.sdf/data/sdf-telemetry.sqlite` (`--db PATH` to change it).
`sdf summary`, `sdf decision`, and `sdf redact` still default to
`sdf-telemetry.sqlite` in the current directory unless you pass `--db`.

| Flag or variable | What it does |
| --- | --- |
| `--host`, `--port`, `--grpc-port` | OTLP bind (defaults `127.0.0.1`, `4318`, `4317`). `--host` does not move the UI |
| `--ui-addr`, `--no-ui` | UI listen address (default `127.0.0.1:4320`), or disable the UI |
| `--store-content` / `SDF_STORE_CONTENT` | Keep prompt, response, tool, and error text (`1` for every agent, or a list such as `qwen,claude-code`) |
| `--otlp-token` / `--otlp-token-file`, or `SDF_OTLP_TOKEN` / `SDF_OTLP_TOKEN_FILE` | Optional bearer token on OTLP writes. Unset leaves the receiver open |
| `--prices bundled\|PATH` | Price table for computed cost (default: the refresh cache, then the bundled table) |
| `--repo`, `--github`, `--budget` | Git checkout, GitHub outcome lookup, and a local budget file |
| `--ledger` / `$SDF_LEDGER` | Opt-in hash-chained ledger. `sdf verify` does not open it. `sdf audit` reads `$SDF_LEDGER`, else a default under `$XDG_DATA_HOME/sdf` or `~/.local/share/sdf`. An older file may still hold an `sdf.task/v1` record. Nothing in this release appends a new task record. |
| `SDF_PRICE_CACHE` / `sdf prices refresh --out` | `SDF_PRICE_CACHE` is the cache directory; `--out` is the output file |

`sdf prices refresh` does not change the table bundled in the binary. It
GETs the public OpenRouter models list (no API key) and writes
`openrouter-models.json` under the user cache directory
([`os.UserCacheDir()`](https://pkg.go.dev/os#UserCacheDir):
`$XDG_CACHE_HOME` when set, otherwise typically `~/.cache` on Linux or
`~/Library/Caches` on macOS), in a `sdf/` subdirectory, unless `--out`
names a file. `SDF_PRICE_CACHE` replaces that `sdf` directory. Default
`sdf summary` uses the cache when it is present; `--prices bundled`
forces the bundled table.

A database written by an older sdf can still hold content until you run
`sdf redact --db PATH`. See
[Content storage](docs/receiver.md#content-storage) and
[File permissions](docs/security.md).

## How it works

[![Overall architecture: coding agents export OTLP to sdf serve, which redacts content by default and writes local SQLite; the UI and sdf summary / sdf decision read that store. sdf verify, the ledger, and the GitHub Action sit beside collection. sdf task is gone. sdf verify checks the working tree and does not open a ledger. The Action does not open a ledger.](docs/diagrams/01-architecture.png)](docs/diagrams/01-architecture.png)

Source: [01-architecture.excalidraw](docs/diagrams/01-architecture.excalidraw) (open in [Excalidraw](https://excalidraw.com); PNG from `npm run render` under `docs/diagrams`).

Agents export OTLP to the local receiver. sdf stores what it needs for
summaries and outcomes, and (by default) drops prompt and tool text
before the row is written. Decisions are recorded separately; the
summary does not infer them from telemetry. `sdf verify` and the
ledger sit beside collection, not in its path.
`sdf verify` checks the working tree and does not open a ledger. The repository workflow that ran the task exam is removed.

## Documentation

| Document | What it covers |
| --- | --- |
| [docs/agents.md](docs/agents.md) | What each tool exports, the settings that point it at the receiver, and how an agent gets the decision brief |
| [docs/receiver.md](docs/receiver.md) | The receiver, content storage, the UI, `sdf init`, backups and `sdf rollback`, and the git hooks |
| [docs/summary.md](docs/summary.md) | How a session is summarized, and how cost is computed |
| [docs/outcomes.md](docs/outcomes.md) | Linking a session to a commit or pull request, decision records, and the local budget |
| [docs/design/decision-category.md](docs/design/decision-category.md) | Optional `category` (unset is SQL `NULL`, displayed as `implementation`) and `decided_by` as a team member's GitHub login. A login is a locked brief constraint, the same as legacy `user`, unless it was taken from the OS username. The exact word `agent` is not |
| [docs/adr/README.md](docs/adr/README.md) | Architecture decision records for the project. [ADR 0001](docs/adr/0001-diagram-tool-excalidraw-vs-tldraw.md) proposes keeping tldraw for the documentation diagrams |
| [docs/security.md](docs/security.md) | Permissions on the SQLite store and ledger files |
| [skills/README.md](skills/README.md) | The `sdf-decisions` skill (record choices with `sdf decision`, `scripts/brief` or `sdf decision brief` at session start, `scripts/check` or `sdf decision check` before a push, merge, release, deploy, or architecture change) |
| [docs/check.md](docs/check.md) | `sdf check` and its cases |
| [docs/ledger.md](docs/ledger.md) | The hash-chained ledger, its encoding, `sdf audit verify` and `sdf audit head`, and what it does not protect against. An older file may still hold an `sdf.task/v1` record. Nothing in this release appends a new task record. |
| [docs/verify.md](docs/verify.md) | `sdf verify`: warn on the working tree when a decision is missing or inactive, or a changed Go file's tests stay green |
| [docs/action.md](docs/action.md) | The old task-exam action. The repository workflow that called it is removed |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Agent guidance, building from source, the command list, and pull-request and post-merge checks |

Design tokens, known gaps, session-boundary research, and diagram
authoring are indexed in
[CONTRIBUTING.md](CONTRIBUTING.md#developer-and-internal-documentation).

Repository history from before this collector is preserved at the git
tag `legacy-v1` (commit `38f45e80ed05fd72e9387c2327d7fd7286bcfac3`).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for pull-request and post-merge
checks. The short path: [Checks](CONTRIBUTING.md#checks). The command
list, building from source, and what an agent should read first are in
that file too.

## Security

See [SECURITY.md](SECURITY.md) for how to report a vulnerability, and
[docs/security.md](docs/security.md) for how sdf protects files on disk.

## License

[Apache License 2.0](LICENSE)

## Star History

<a href="https://www.star-history.com/#paulpham157/sdf&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=paulpham157/sdf&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=paulpham157/sdf&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=paulpham157/sdf&type=date&legend=top-left" />
 </picture>
</a>
