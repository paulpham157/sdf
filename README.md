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

SDF receives the OpenTelemetry (OTLP) traces, metrics, and logs that
coding agents export and stores them in local SQLite. It computes a
cost per session and links sessions to commits, and with `--github` to
the pull requests for those commits and whether they merged. The
distinctive figure is merged session cost: the computed cost of merged
sessions, divided by how many there are.

The decision layer records who decided, why, and which alternatives were
considered, and links each decision to the sessions and commits that
implemented it. The UI shows them as a graph.

SDF runs on your machine and listens on `127.0.0.1`. It does not launch,
route, or sandbox the agents; it only listens. The receiver needs no API
key or network connection. **Selective storage is always on. The store
keeps prompt and response text, file paths, one shell command per tool
call, the tail of a failed command, and error class and message.**
A database written by an older sdf can still hold raw content until you run
`sdf redact --db PATH`; see [Content storage](docs/receiver.md#content-storage).
Authentication is off by default; keep the binds on localhost.

[![SDF UI: the Decisions page, showing a chapter's decisions as a graph with chosen, not-taken, locked and conflicting paths, plus a timeline replay](docs/images/decisions-ui.png)](docs/images/decisions-ui.png)

## Quickstart

You need a supported coding agent already installed, and Go 1.26 or
newer.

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

`sdf install` creates `~/.sdf/{bin,config,log,data}`, copies the binary to
`~/.sdf/bin/sdf`, and migrates known files from `~/.config/sdf`. It prints
PATH guidance and does not edit shell rc files. `sdf start` self-daemonizes
and writes rotating logs under `~/.sdf/log/`. Both `serve` and `start`
default the store to `~/.sdf/data/sdf-telemetry.sqlite`. `sdf serve` and
`sdf start` listen for OTLP/HTTP on `127.0.0.1:4318`. `sdf-server` listens
for that HTTP port, for OTLP/gRPC on `127.0.0.1:4317`, and serves the UI at
<http://127.0.0.1:4320/> and requires a per-user token
(see [sdf-server authentication](docs/receiver.md#sdf-server-authentication)).
In another terminal:

```bash
sdf init claude-code --write   # or codex, pi, qwen, grok
sdf init --check
```

Restart the agent so it reads the new settings, use it as usual, then
open the UI served by `sdf-server` at <http://127.0.0.1:4320/>, or run
`sdf summary`. The default store is `~/.sdf/data/sdf-telemetry.sqlite`,
the same file the daemon writes. `SDF_DB` or `--db` selects another file.
When `~/.sdf/config/serve.json` sets `db`, that path is the default.
A `sdf-telemetry.sqlite` in the current directory is not used unless one
of those names it.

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

Claude Code, Codex CLI, Qwen Code, Grok Build (`grok`), and Pi. The tools
do not emit the same signals; a field the summary cannot find is reported
as not present. What each tool exports, and how to point it at the
receiver, is in [docs/agents.md](docs/agents.md).

## Commands and configuration

Every command prints its flags with `--help` (or `sdf help <command>`).
The command list is in [CONTRIBUTING.md](CONTRIBUTING.md#usage). Flags,
defaults, content storage, and the optional token are in
[docs/receiver.md](docs/receiver.md).

## How it works

[![Overall architecture: coding agents export OTLP to sdf serve, which applies selective storage and writes local SQLite; the UI and sdf summary / sdf decision read that store.](docs/diagrams/01-architecture.png)](docs/diagrams/01-architecture.png)

## Documentation

| Document | What it covers |
| --- | --- |
| [docs/agents.md](docs/agents.md) | What each tool exports and how to point it at the receiver |
| [docs/receiver.md](docs/receiver.md) | The receiver, content storage, the UI, `sdf init`, backups and `sdf rollback`, git hooks |
| [docs/summary.md](docs/summary.md) | How a session is summarized and how cost is computed |
| [docs/outcomes.md](docs/outcomes.md) | Linking sessions to commits and pull requests, decision records, the local budget |
| [docs/compare.md](docs/compare.md) | Session labels, `sdf compare`, and `sdf reverts` for harness evaluation |
| [docs/recall.md](docs/recall.md) | Decision and link recall (`sdf decision recall`) |
| [docs/check.md](docs/check.md) | `sdf check` and its cases |
| [docs/verify.md](docs/verify.md) | `sdf verify` |
| [docs/ledger.md](docs/ledger.md) | The optional hash-chained ledger and `sdf audit` |
| [docs/report.md](docs/report.md) | `sdf report`: a task, its criteria, its evidence, and verdict hashes from the ledger |
| [docs/security.md](docs/security.md) | Permissions on the SQLite store and ledger files |
| [docs/design/decision-category.md](docs/design/decision-category.md) | The `category` and `decided_by` fields of a decision |
| [docs/adr/README.md](docs/adr/README.md) | Architecture decision records |
| [skills/README.md](skills/README.md) | The `sdf-decisions` skill |

Design tokens, known gaps, and research notes are indexed in
[CONTRIBUTING.md](CONTRIBUTING.md#developer-and-internal-documentation).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md): building from source, the
command list, and the pull-request and post-merge checks.

## Security

See [SECURITY.md](SECURITY.md) for how to report a vulnerability, and
[docs/security.md](docs/security.md) for how sdf protects files on disk.

## License

[Apache License 2.0](LICENSE)
