# AGENTS.md

SDF is a Go collector. It receives OpenTelemetry from coding agents and
summarizes a session. It does not launch or sandbox agents.

Per-user layout after `sdf install`: `~/.sdf/{bin,config,log,data}`. Daemon
commands are `sdf start|stop|status|restart` (macOS/Linux self-daemonize;
Windows refuses them). Foreground remains `sdf serve`. The default DB for serve, start, and the
other commands is `~/.sdf/data/sdf-telemetry.sqlite` (`SDF_DB` or `--db`
overrides; a `sdf-telemetry.sqlite` in the working directory is not opened).
Daemon logs:
`~/.sdf/log/sdf.log` and `sdf-error.log` (in-process rotate ~50MB × 10).

Go 1.26 or newer. The SQLite driver is pure Go (`modernc.org/sqlite`), so keep
`CGO_ENABLED=0`. `make build` does.

```bash
make build         # static binaries ./sdf and ./sdf-server
make test          # go test ./...
make fmt-check     # gofmt -l, fails if anything differs
make staticcheck   # staticcheck 2026.2.2 (honnef.co/go/tools v0.8.2)
make vet
make race          # go test -race
make e2e           # builds ./sdf and ./sdf-server; HTTP on sdf, gRPC and the UI on sdf-server
make pricing-audit # go run ./tools/pricingaudit -format text
```

`make e2e` needs the built binary. Plain `go test ./...` does not run it,
because that package builds only with `-tags e2e`.

CI runs `fmt-check`, `staticcheck`, `vet`, and `test` on a pull request, and
adds `race` and `e2e` after merge. Neither deploys nor publishes a release;
`release.yml` creates a draft GitHub Release only when a `v*` tag is pushed.
Details are in `CONTRIBUTING.md`.

`tests/samples/` is hand-written OTLP marked `sdf.fixture=sample`. Do not
replace it with a capture from a live agent.

Code that creates, overwrites, or removes a user file goes through
`internal/backup` (`Run.Write`, `Run.Remove`, `Run.External`), which copies
the file into the backup journal `~/.sdf/backups` first.
`TestWritesGoThroughBackup` fails on a direct `os` write. The rule and its
allowlist are in `CONTRIBUTING.md` under "Code that writes a user file".

Docs: `README.md` is the short overview. `docs/` is what the public site
publishes (what each agent exports, the receiver, content storage and
`sdf redact`, the summary and computed cost, outcomes, decision records
and the local budget, `sdf check`, tasks and `sdf verify`, the ledger and
`sdf audit`, session labels and `sdf compare`). Known gaps (`dev-docs/gaps.md`), session-boundary research
(`dev-docs/research/session-boundary.md`), user-prompt extraction
(`dev-docs/research/user-prompt-extraction.md`, with the experimental
filter in `internal/promptextract`), design tokens
(`design/tokens.md`), and diagram authoring (`dev-docs/diagrams.md`) stay
in the repository. The index is in `CONTRIBUTING.md`. Skill pages live
in `skills/` and are published under Reference. Record user-visible
changes in `CHANGELOG.md` under `[Unreleased]`. When behavior changes,
update the doc that describes it rather than growing the README.

`CONTRIBUTING.md` holds the command list, how to build from a clone, and
which of these to read first.

## Grok overlay

Shared pack in `.grok/` (see `.grok/README.md`). Sync: `./.grok/scripts/sync-grok-overlay.sh`.

## Agent skills

### Issue tracker

GitHub issues via `gh` (repo is public). See `docs/agents/issue-tracker.md`. A pull request is `PR#123`. An issue is `ticket 123` (`/ship ticket 123`).

### Domain docs

Single-context: `GLOSSARY.md` + `docs/adr/` at the repo root. See `docs/agents/domain.md`.
