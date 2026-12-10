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
data in SQLite. Prompt, response, tool, and error text is dropped before
storing unless you opt in with `--store-content`. You can collect this
information without sending telemetry to an outside SaaS. It does not
launch, route, or sandbox the agents; it only listens. The receiver needs
no API key or network connection.

[![SDF UI: the Decisions page, showing a chapter's decisions as a graph with chosen, not-taken, locked and conflicting paths, plus a timeline replay](images/decisions-ui.png)](images/decisions-ui.png)

## Quickstart

You need a supported coding agent already installed, and Go 1.26 or
newer. Install from the [v0.1.0 release](https://github.com/paulpham157/sdf/releases/tag/v0.1.0)
or with:

```bash
go install github.com/paulpham157/sdf/cmd/sdf@latest
sdf serve
```

It listens for OTLP/HTTP on `127.0.0.1:4318` and OTLP/gRPC on
`127.0.0.1:4317`, writes `sdf-telemetry.sqlite` in the current directory,
and serves the UI at <http://127.0.0.1:4320/>. Leave it running. In
another terminal:

```bash
sdf init claude-code --write   # or codex, pi, qwen, grok
sdf init --check
```

Restart the agent so it reads the new settings, use it as usual, then
open <http://127.0.0.1:4320/> or run `sdf summary`.

The full install notes, feature list, and command reference live in the
[repository README](https://github.com/paulpham157/sdf#readme).

## How it works

[![Overall architecture: coding agents export OTLP to sdf serve, which redacts content by default and writes local SQLite; the UI and sdf summary / sdf decision read that store. Optional task declare, sdf verify, the ledger, and the GitHub Action sit beside collection. sdf verify checks the working tree and does not open a ledger. This repository does not run the Action.](diagrams/01-architecture.png)](diagrams/01-architecture.png)

Source: [01-architecture.tldr](diagrams/01-architecture.tldr) (open in [tldraw](https://www.tldraw.com); the official file extension is `.tldr`).

Agents export OTLP to the local receiver. sdf stores what it needs for
summaries and outcomes, and (by default) drops prompt and tool text
before the row is written. Decisions are recorded separately; the
summary does not infer them from telemetry. Task declaration, verify,
and the ledger are optional and sit beside collection, not in its path.
`sdf verify` checks the working tree. It does not open a ledger. The repository workflow that ran the task exam is removed.

## Documentation

| Document | What it covers |
| --- | --- |
| [Agents](agents.md) | What each tool exports, the settings that point it at the receiver, and how an agent gets the decision brief |
| [Receiver](receiver.md) | The receiver, content storage, the UI, `sdf init`, and the git hooks |
| [Summary](summary.md) | How a session is summarized, and how cost is computed |
| [Outcomes](outcomes.md) | Linking a session to a commit or pull request, decision records, and the local budget |
| [File permissions](security.md) | Permissions on the SQLite store and ledger files |
| [Agent skills](skills/README.md) | The `sdf-decisions` skill (record choices with `sdf decision`, `scripts/brief` at session start, `scripts/check` before a push, merge, release, deploy, or architecture change) and the `sdf-task` skill (the task is `$SDF_TASK`, do not edit `.sdf/tasks` or designated files; `sdf verify` checks the working tree; the prompt is unproven) |
| [Check the summary](check.md) | `sdf check` and its cases |
| [Ledger](ledger.md) | The hash-chained ledger, its encoding, `sdf audit verify` and `sdf audit head`, and what it does not protect against |
| [Tasks](tasks.md) | `sdf task declare` and `sdf task show`: a task's acceptance criteria, hashed before an agent runs |
| [Verify](verify.md) | `sdf verify`: warn on the working tree when a decision is missing or inactive, or a changed Go file's tests stay green |
| [GitHub Action](action.md) | The old task-exam action. The repository workflow that called it is removed |
| [Decision categories](design/decision-category.md) | Optional `category` (unset is SQL `NULL`, displayed as `implementation`) and `decided_by` as a team member's GitHub login. A login is a locked brief constraint, the same as legacy `user`, unless it was taken from the OS username. The exact word `agent` is not |
| [Storage concurrency](design/storage-concurrency.md) | Measured options for many agents on one SQLite file: one writer, SQLite tuning, Postgres, and other embedded engines. The harness is `bench/concurrency`. The collector is unchanged |
| [Architecture decisions](adr/README.md) | Records of choices about the project. The first one, still proposed, recommends keeping tldraw for the documentation diagrams |

The product site is [softwaredecisionfabric.tech](https://softwaredecisionfabric.tech/).
Source, issues, and releases are on [GitHub](https://github.com/paulpham157/sdf).
