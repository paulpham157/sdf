---
name: verify-sdf
description: "Drive the sdf CLI the way a user does and keep the proof. Use for sdf init grok internal spans, session-reader cursors (start-up bookmark, restart skip) and sdf import-sessions, sdf verify on the working tree, an owner confirm that makes that hypothesis active for sdf verify, the backup journal and sdf rollback, selective storage and sdf redact on a raw store, session labels with sdf compare and sdf reverts, Grok session.sqlite reasoning (the 16 KB cut on a UTF-8 boundary, whitespace-only blocks, retry after a failed insert), Claude Code thinking blocks stored as sdf.session.reasoning, sdf ingest-session and the deprecated --read-sessions, the Quickstart and missing-command greeting that lead with sdf start and sdf stop, the Windows user path that names sdf start, Windows sdf start stop status and the health check, or any time a change must be shown on the built binary rather than a unit test."
---

# Verify sdf

sdf is a local CLI. This skill builds `./cmd/sdf` once, then runs `sdf init grok` in a throwaway `HOME` and `GROK_HOME`. It does not start `sdf serve`. A down receiver can make `sdf init grok --check` exit 1. That exit is the probe, not the internal-span line.

Evidence lives in `~/.cache/verify-sdf/runs/<stamp>/`. Cleanup deletes only the temp home the drive created.

## Launch

From the repo root:

```bash
stamp=$(date +%Y%m%dT%H%M%S)
export VERIFY_SDF_EVIDENCE="$HOME/.cache/verify-sdf/runs/$stamp"
mkdir -p "$VERIFY_SDF_EVIDENCE"
export VERIFY_SDF_BIN="$VERIFY_SDF_EVIDENCE/sdf"
CGO_ENABLED=0 go build -o "$VERIFY_SDF_BIN" ./cmd/sdf
```

Ready means `$VERIFY_SDF_BIN` exists and `init --help` exits 0. There is no server port and no migration.

Teardown is in Cleanup. Do not `go build -o ./sdf` into the repo root for a proof run. That path is the developer binary, and a shared `./sdf` mixes runs.

## Doctor

Run this before a drive when a command looks wrong. It only reads.

```bash
test -x "$VERIFY_SDF_BIN"
"$VERIFY_SDF_BIN" init --help | grep -F grok
```

Both must succeed. `init --help` prints `grok` in the usage line. If the binary is missing, repeat Launch. Do not point `VERIFY_SDF_BIN` at a binary this run did not build.

Before a working-tree trust drive, this also has to succeed:

```bash
"$VERIFY_SDF_BIN" verify --help | grep -F -- --decision
```

Before an owner-confirm drive, these also have to succeed:

```bash
"$VERIFY_SDF_BIN" decision confirm --help | grep -F -- --id
"$VERIFY_SDF_BIN" verify --help | grep -F -- --decision
```

Before a rollback drive, these have to succeed:

```bash
"$VERIFY_SDF_BIN" --help | grep '^  rollback'
command -v jq git
```

Before a labels-compare drive, these have to succeed:

```bash
"$VERIFY_SDF_BIN" --help | grep -E '^  (label|compare|reverts) '
command -v curl jq git sqlite3
```

Before a session-reasoning drive, these have to succeed:

```bash
"$VERIFY_SDF_BIN" ingest-session --help | grep -F -- --path
command -v python3 curl
```

Before a Claude Code thinking drive, these have to succeed:

```bash
"$VERIFY_SDF_BIN" import-sessions --help | grep -F -- --db
command -v python3 curl sqlite3
```

Before a user-start drive, this also has to succeed:

```bash
"$VERIFY_SDF_BIN" --help | grep -F foreground
```

Before a Windows daemon drive, this also has to succeed on Windows:

```bash
"$VERIFY_SDF_BIN" start --help | grep -F Windows
command -v curl tasklist
```

On a host that is not Windows, skip that drive after it records `unrun`. Do not start a Mac daemon to stand in for it.

## Drive

The drive is `.grok/skills/verify-sdf/scripts/drive-init-grok.sh`. It is one shot per feature. Each shot uses its own temp directory for `HOME` and `GROK_HOME`, unsets `GROK_INTERNAL_OTLP_TRACES_ENDPOINT` and `GROK_INTERNAL_OTLP_HEADERS`, and writes stdout, stderr, the sdf exit code, and `result.txt` under `$VERIFY_SDF_EVIDENCE/<feature>/`.

```bash
.grok/skills/verify-sdf/scripts/drive-init-grok.sh <feature>
```

`<feature>` is one of `loopback-print`, `non-loopback-warning`, `check-unset`, `write-omits-variables`. The script exits 0 only when that feature's observable checks pass. `check-unset` does not fail because the receiver probe exited 1.

Working-tree trust uses a second helper. It builds nothing. It writes the same evidence files under `$VERIFY_SDF_EVIDENCE/<feature>/`, plus `tree.txt` when it edits a fixture file.

```bash
.grok/skills/verify-sdf/scripts/drive-verify-trust.sh <feature>
```

`<feature>` is one of `trust-missing`, `trust-inactive`, `trust-red`, `trust-green`, `trust-unscored-text`, `trust-unscored-compile`, `trust-reject-old`. The script uses a temp git module and a temp `--db`. It does not open `~/.sdf` or the repository's database.

Do not point the drive at the sdf checkout. Use the temp module the script builds.

The backup journal and `sdf rollback` use a third helper. It runs several `sdf` commands per feature, each under `env -i` with a temp `HOME`, so it never opens the real `~/.sdf`, `~/.grok` or `~/.gitconfig`. It needs `jq` and `git`.

```bash
.grok/skills/verify-sdf/scripts/drive-rollback.sh <feature>
```

`<feature>` is one of `rollback-empty`, `rollback-restores-init`, `rollback-gitconfig`, `backup-refused`, `rollback-drift-force`, `rollback-chain-prune`. `command.txt` and `exit-code.txt` hold one line per `sdf` command, and `sets.json` is the last `sdf rollback --json` the drive read.

An owner confirm uses a fourth helper. It builds nothing. It writes the same evidence files under `$VERIFY_SDF_EVIDENCE/<feature>/`. `command.txt` and `exit-code.txt` hold one line per command.

```bash
.grok/skills/verify-sdf/scripts/drive-confirm.sh <feature>
```

`<feature>` is one of `confirm-before`, `confirm-after`, `confirm-unconfirmed`, `confirm-closed`, `confirm-doc`. The script uses a temp git module and a temp `--db`. It does not open `~/.sdf`. `confirm-doc` reads `docs/verify.md` in this repo.

Selective storage uses a fifth helper. It starts `sdf serve` on a temp `--db` and a free port, so it never touches a daemon on 4317, 4318 or 4320. `removed-flag` also needs `VERIFY_SDF_SERVER_BIN`, and `redact-raw-store`, `redact-wal` and `redact-twice-backup` need `VERIFY_SDF_BASE_BIN`, an `sdf` built at a commit that still has `--store-content` (see the feature file).

```bash
.grok/skills/verify-sdf/scripts/drive-selective-storage.sh <feature>
```

`<feature>` is one of `fresh-grok-session`, `removed-flag`, `ingest-commit-ids`, `redact-raw-store`, `path-secret`, `path-cap`, `redact-wal`, `redact-twice-backup`. It needs `jq`, `python3`, `curl` and `perl`.

Session labels, `sdf compare` and `sdf reverts` use a fifth helper. It seeds sessions by POSTing the priced-session check case to a temp `sdf serve` on a spare port (`VERIFY_SDF_PORT`, default 14318), stops that server, then runs every `sdf` call under `env -i` with a temp `HOME` and `--db`. It needs `curl`, `jq`, `git` and `sqlite3`.

```bash
.grok/skills/verify-sdf/scripts/drive-labels-compare.sh <feature>
```

`<feature>` is one of `label-cap`, `label-no-content`, `compare-variants`, `compare-task-repeats`, `compare-parent-run`, `reverts-flagged`, `labels-docs`.

Session reading uses a sixth helper. It plants hand-written Grok `session.sqlite` folders and transcripts under a temp `HOME`, starts `sdf serve` on a temp `--db` and a free port, and reads the stored rows. `read-sessions-deprecated` also needs `VERIFY_SDF_SERVER_BIN`, and `base-before` needs `VERIFY_SDF_BASE_BIN`, an `sdf` built at the commit before session reading was always on.

```bash
.grok/skills/verify-sdf/scripts/drive-session-reasoning.sh <feature>
```

`<feature>` is one of `serve-reads-sqlite`, `reasoning-cap`, `reasoning-utf8`, `reasoning-whitespace`, `reasoning-retry`, `bad-sqlite`, `ingest-session`, `reasoning-selective`, `path-writes-default`, `reasoning-append`, `read-sessions-deprecated`, `base-before`. It needs `python3` and `curl`. Since session cursors, `serve-reads-sqlite`, `path-writes-default` and `reasoning-append` fail at head: start-up bookmarks the files they plant before the start (see `features/session-cursors.md`).

Session cursors and `sdf import-sessions` use their own helper. It plants the same fixtures under a temp `HOME`, starts `sdf serve` or `sdf-server` on a temp `--db` and a free port, and reads the store with `sqlite3 -readonly`. `server-bookmark` needs `VERIFY_SDF_SERVER_BIN`. `cursor-schema` uses `VERIFY_SDF_BASE_BIN` when set.

```bash
.grok/skills/verify-sdf/scripts/drive-session-cursors.sh <feature>
```

`<feature>` is one of `serve-bookmark`, `server-bookmark`, `restart-skips`, `import-sessions`, `cursor-schema`, `import-help`. It needs `python3`, `curl` and `sqlite3`, and prints its transcript on stdout.

Claude Code thinking uses its own helper. It plants hand-written `.jsonl` transcripts under a temp `HOME`, starts `sdf serve` on a temp `--db` and a free port, and reads the store with `sqlite3 -readonly`. `docs` reads the repository files and starts no server.

```bash
.grok/skills/verify-sdf/scripts/drive-claude-thinking.sh <feature>
```

`<feature>` is one of `three-blocks`, `cap-utf8`, `signature`, `live-bookmark`, `import-sessions`, `docs`. It needs `python3`, `curl` and `sqlite3`, and prints its transcript on stdout.

The Quickstart, the missing-command greeting, the foreground `sdf serve` docs, the Windows user path, and `sdf start --help` use their own helper. It reads `README.md`, `docs/index.md`, and `docs/receiver.md` from `$VERIFY_SDF_REPO` (default: this checkout) and runs `sdf` with no arguments, `sdf --help`, `sdf serve --help`, and `sdf start --help` under `env -i` with a temp `HOME`. It does not start the daemon.

```bash
.grok/skills/verify-sdf/scripts/drive-user-start.sh <feature>
```

`<feature>` is one of `missing-command`, `quickstart-readme`, `quickstart-index`, `serve-foreground`, `windows-path`, `start-help`.

The Windows daemon commands use their own helper. On Windows it starts `sdf` under a throwaway `HOME` and `USERPROFILE`, default port 4318, and checks status, health, a closed starting console, stop, and a foreign pid. On a host that is not Windows it records `unrun` and exits 2. A Mac `sdf start` is not a substitute.

```bash
.grok/skills/verify-sdf/scripts/drive-windows-daemon.sh <feature>
```

`<feature>` is one of `start-status-health`, `console-close`, `stop-health`, `foreign-pid`.

Idle CPU after the initial session scan uses its own helper. It clones a sessions tree into a temp `HOME` and runs one `sdf-server`. Run it once for a base build and once for head.

```bash
VERIFY_SDF_IDLE_BIN="$VERIFY_SDF_EVIDENCE/sdf-server" .grok/skills/verify-sdf/scripts/drive-idle-cpu.sh head
```

Read `features/README.md` and the feature file before driving. Drive the feature the file names. Do not call a Go test and call that the proof.

## Evidence

Each feature directory contains:

- `command.txt`, the argv
- `stdout.txt` and `stderr.txt`
- `exit-code.txt`, the sdf process status
- `result.txt`, `pass` or the first failed check

A proof shows the command and the resulting state. For a print, that is the stdout lines. For a write, that is stdout plus the file bytes not containing `GROK_INTERNAL_OTLP`. For `--check`, that is the report line and the absence of the header value on that line.

Mocks are not used. The script builds nothing itself. Launch already produced the binary. `sdf init` without `--write` must leave `config.toml` absent. The script checks that path.

## Cleanup

Each drive script deletes its temp directory when it exits, including on failure. Do not `kill` by process name. The drive does not leave a server.

To drop a run's binary but keep the proof:

```bash
rm -f "$VERIFY_SDF_EVIDENCE/sdf"
```

Leave `stdout.txt`, `stderr.txt`, `exit-code.txt`, `command.txt`, and `result.txt` in place. A cleanup that deletes those files failed.

## Helpers

`.grok/skills/verify-sdf/scripts/drive-init-grok.sh` drives `sdf init grok`. `.grok/skills/verify-sdf/scripts/drive-verify-trust.sh` drives `sdf verify`. `.grok/skills/verify-sdf/scripts/drive-rollback.sh` drives the backup journal and `sdf rollback`. `.grok/skills/verify-sdf/scripts/drive-confirm.sh` drives an owner confirm. `.grok/skills/verify-sdf/scripts/drive-selective-storage.sh` drives selective storage and `sdf redact`, with payloads from `drive-selective-otlp.py`. `.grok/skills/verify-sdf/scripts/drive-labels-compare.sh` drives `sdf label`, `sdf compare` and `sdf reverts`. `.grok/skills/verify-sdf/scripts/drive-session-reasoning.sh` drives session reading and `sdf ingest-session`, with session folders from `drive-session-fixture.py`. `.grok/skills/verify-sdf/scripts/drive-session-cursors.sh` drives session-reader cursors and `sdf import-sessions`. `.grok/skills/verify-sdf/scripts/drive-claude-thinking.sh` drives Claude Code thinking capture, with transcripts from `drive-claude-thinking-fixture.py`. `.grok/skills/verify-sdf/scripts/drive-user-start.sh` drives the Quickstart, the missing-command greeting, the foreground `sdf serve` docs, the Windows user path, and `sdf start --help`. `.grok/skills/verify-sdf/scripts/drive-windows-daemon.sh` drives Windows `sdf start`, `sdf status`, the health check, a closed starting console, `sdf stop`, and a foreign pid. `.grok/skills/verify-sdf/scripts/drive-idle-cpu.sh` samples `sdf-server` idle CPU on a cloned sessions tree. Invoke each with `VERIFY_SDF_BIN` and `VERIFY_SDF_EVIDENCE` set, as in Drive.
