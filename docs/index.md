# Software Decision Fabric

A local OpenTelemetry collector and decision ledger for coding agents.

The distinctive figure is merged session cost. SDF links each
agent's OTLP traces to commits, and with `--github` to the pull
requests for those commits and whether they merged or were closed
without merging. Without `--github`, accepted stays unknown. That
figure is the computed cost of merged sessions, divided by how many
there are — not only token or session counts.

The decision layer records who decided (a GitHub login; the legacy words `user` and `agent` are still accepted, see [Decision records](outcomes.md#decision-records)), why, and which
alternatives were considered, and links each decision to the sessions and
commits that implemented it. The Decisions graph shows the path taken,
paths not taken, blocked or conflicting points, and the cost of that
chapter's sessions.

SDF runs entirely on your machine: it listens on `127.0.0.1` and stores
data in SQLite. Selective storage is always on. The store keeps prompt
and response text, file paths, one shell command per tool call, the tail
of a failed command, and error class and message. You can collect this
information without sending telemetry to an outside SaaS. It does not
launch, route, or sandbox the agents; it only listens. The receiver needs
no API key or network connection.

[![SDF UI: the Decisions page, showing a chapter's decisions as a graph with chosen, not-taken, locked and conflicting paths, plus a timeline replay](images/decisions-ui.png)](images/decisions-ui.png)

## Quickstart

You need a supported coding agent already installed, and Go 1.26 or
newer. Install the current `main` branch with:

```bash
go install github.com/paulpham157/sdf/cmd/sdf@main
sdf install
sdf start
sdf status
```

On macOS and Linux, `sdf start` runs the receiver in the background.
`sdf status` shows whether it is running. Stop it with `sdf stop`.
`sdf serve` is the foreground command, for people developing SDF.
On Windows, `sdf start` runs the receiver in the background the same way.
`sdf status` and `sdf stop` manage that daemon.

`sdf start` listens for OTLP/HTTP on `127.0.0.1:4318` and writes
`~/.sdf/data/sdf-telemetry.sqlite`. `sdf-server` listens for that HTTP
port, for OTLP/gRPC on `127.0.0.1:4317`, and serves the UI at
<http://127.0.0.1:4320/>. Leave the receiver running. In another terminal:

```bash
sdf init claude-code --write   # or codex, pi, qwen, grok
sdf init --check
```

Restart the agent so it reads the new settings, use it as usual, then
open the UI served by `sdf-server` at <http://127.0.0.1:4320/>, or run
`sdf summary`. The default store is `~/.sdf/data/sdf-telemetry.sqlite`,
the same file `sdf serve` writes. `SDF_DB` or `--db` selects another file.
When `~/.sdf/config/serve.json` sets `db`, that path is the default.
A `sdf-telemetry.sqlite` in the current directory is not used unless one
of those names it.

The full install notes, feature list, and command reference live in the
[repository README](https://github.com/paulpham157/sdf#readme).

## How it works

[![Overall architecture: coding agents export OTLP to sdf serve, which applies selective storage and writes local SQLite; the UI and sdf summary / sdf decision read that store. sdf verify, the ledger, and the GitHub Action sit beside collection. sdf task is gone. sdf verify checks the working tree and does not open a ledger. The Action does not open a ledger.](diagrams/01-architecture.png)](diagrams/01-architecture.png)

Source: [01-architecture.excalidraw](diagrams/01-architecture.excalidraw) (open in [Excalidraw](https://excalidraw.com); PNG from `npm run render` under `docs/diagrams`).

Agents export OTLP to the local receiver. sdf stores what it needs for
summaries and outcomes, and applies selective storage before the row
is written. Decisions are recorded separately; the
summary does not infer them from telemetry. `sdf verify` and the
ledger sit beside collection, not in its path.
`sdf verify` checks the working tree. It does not open a ledger. The repository workflow that ran the task exam is removed.

## Documentation

| Document | What it covers |
| --- | --- |
| [Agents](agents.md) | What each tool exports, the settings that point it at the receiver, and how an agent gets the decision brief |
| [Receiver](receiver.md) | The receiver, content storage, the UI, `sdf init`, backups and `sdf rollback`, and the git hooks |
| [Summary](summary.md) | How a session is summarized, and how cost is computed |
| [Outcomes](outcomes.md) | Linking a session to a commit or pull request, decision records, and the local budget |
| [Session labels and compare](compare.md) | `sdf label`, `sdf compare`, and `sdf reverts` for harness evaluation |
| [File permissions](security.md) | Permissions on the SQLite store and ledger files |
| [Agent skills](skills/README.md) | The `sdf-decisions` skill (record choices with `sdf decision`, `scripts/brief` at session start, `scripts/check` before a push, merge, release, deploy, or architecture change) |
| [Check the summary](check.md) | `sdf check` and its cases |
| [Ledger](ledger.md) | The hash-chained ledger, its encoding, `sdf audit verify` and `sdf audit head`, and what it does not protect against. An older file may still hold an `sdf.task/v1` record. Nothing in this release appends a new task record. |
| [Report](report.md) | `sdf report`: one task, its criteria, its evidence, and each verdict hash, read from the ledger |
| [Verify](verify.md) | `sdf verify`: warn on the working tree when a decision is missing or inactive, or a changed Go file's tests stay green |
| [GitHub Action](action.md) | The old task-exam action. `ledger` defaults to false and the job ends ERROR. `ledger: true` pins `sdf audit head` in the job summary. The repository workflow that called the action is removed |
| [Decision categories](design/decision-category.md) | Optional `category` (unset is SQL `NULL`, displayed as `implementation`) and `decided_by` as a team member's GitHub login. A login is a locked brief constraint, the same as legacy `user`, unless it was taken from the OS username. The exact word `agent` is not |
| [Storage concurrency](design/storage-concurrency.md) | Measured options for many agents on one SQLite file: one writer, SQLite tuning, Postgres, and other embedded engines. The harness is `bench/concurrency`. The collector is unchanged |
| [Architecture decisions](adr/README.md) | Records of choices about the project. The first one, still proposed, recommends keeping tldraw for the documentation diagrams |

The product site is [softwaredecisionfabric.tech](https://softwaredecisionfabric.tech/).
Source, issues, and releases are on [GitHub](https://github.com/paulpham157/sdf).
