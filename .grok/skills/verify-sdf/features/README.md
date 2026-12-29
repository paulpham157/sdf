# sdf CLI verification map

This directory is the maintained source for verifying `sdf init grok` internal spans, `sdf verify` on the working tree, an owner confirm for that verify, the backup journal with `sdf rollback`, session labels with `sdf compare` and `sdf reverts`, the Quickstart and missing-command greeting that lead with `sdf start` and `sdf stop`, the Windows user path that names `sdf start`, and the Windows daemon commands, on the built binary. Read this index, then use the matching feature file.

## Baseline preconditions

- Build `./cmd/sdf` with `CGO_ENABLED=0` into `$VERIFY_SDF_EVIDENCE/sdf`. Do not reuse a binary from another run.
- Set `VERIFY_SDF_BIN` to that binary and `VERIFY_SDF_EVIDENCE` to `~/.cache/verify-sdf/runs/<stamp>`.
- Each drive gets a fresh temp `HOME` and `GROK_HOME`. The parent shell's `GROK_INTERNAL_OTLP_TRACES_ENDPOINT` and `GROK_INTERNAL_OTLP_HEADERS` are unset for the child.
- Do not start `sdf serve` for these four features. `--check` may exit 1 when nothing listens on port 4318. The feature `check-unset` ignores that status.
- Run Doctor from `../SKILL.md` when a drive fails before the expected stdout check.

## Driving conventions

- Start from the baseline. One feature per `drive-init-grok.sh`, `drive-verify-trust.sh`, `drive-rollback.sh`, or `drive-confirm.sh` invocation. Working-tree trust does not use the init `HOME`. The rollback drive makes its own temp `HOME` and clears the environment for every `sdf` call. The owner-confirm drive makes its own temp `HOME`, unsets `SDF_DB`, and passes `--db`.
- Treat the lines in each feature file as literal.
- Record `command.txt`, `stdout.txt`, `stderr.txt`, `exit-code.txt`, and `result.txt`.
- Do not delete those files during cleanup.

## Proof and skip reporting

- Capture the command and the resulting stdout, and for a write the two files.
- A unit test is not a substitute for a feature in this map.
- Report an unrun feature as unrun. Do not mark it verified because another feature passed.

## Feature entry contract

Each feature file has an H1, one paragraph, then four H2 sections: `Sub-features`, `How to get to it (user POV)`, `Driving it with <its drive script>`, `Gotchas`.

## Features

- [Loopback print](./loopback-print.md) prints the internal-span lines, creates no file, and prints no identity warning.
- [Non-loopback warning](./non-loopback-warning.md) prints the identity warning and that host's traces URL.
- [Check unset](./check-unset.md) reports both halves false and does not print a header value.
- [Write omits variables](./write-omits-variables.md) prints the lines and leaves both written files free of the variable names.
- [Working tree trust](./working-tree-trust.md) runs `sdf verify --decision` in a temp module and checks the decision line, the trust line, the exit code, and that the fixture file is unchanged.
- [Backup journal and rollback](./backup-rollback.md) writes with `sdf init` in a temp home, then checks the backup set, the refusal when no backup can be made, `sdf rollback` with and without `--force`, and `--prune`.
- [Selective storage](./selective-storage.md) feeds `sdf serve` one Grok session and reads every stored row, checks that `--store-content` and `SDF_STORE_CONTENT` exit 2, and runs `sdf redact` twice on a copy of a raw store the base binary wrote.
- [Session labels, compare and reverts](./labels-compare.md) seeds sessions through a temp `sdf serve`, then checks the label cap, that no prompt or tool text is stored, compare by variant, task and parent run, and `sdf reverts` on a temp git repo.
- [Session reasoning](./session-reasoning.md) plants hand-written Grok `session.sqlite` folders and transcripts under a temp home, runs `sdf serve` with no option, and reads the `sdf.session.reasoning` and `path_writes` rows (including the 16 KB cut on a UTF-8 boundary, a whitespace-only block, and a retry after a refused insert); it also runs `sdf ingest-session` twice and checks the one deprecation line for `--read-sessions`, `SDF_READ_SESSIONS` and `read_sessions`.
- [Session cursors](./session-cursors.md) starts `sdf serve` and `sdf-server` on planted history and checks nothing historical is stored, an append is, a restart opens no unchanged file, `sdf import-sessions` backfills once and is idempotent, and the `session_cursors` migration only adds a table.
- [Claude Code thinking](./claude-thinking.md) plants hand-written Claude Code `.jsonl` transcripts under a temp home, runs `sdf serve` or `sdf import-sessions`, and reads the `sdf.session.reasoning` and `path_writes` rows (including the 16 KB cut on a UTF-8 boundary, a skipped empty block, a live bookmark, and the confirmed docs shape).
- [Owner confirm](./owner-confirm.md) runs `sdf decision confirm --id` on a hypothesis in a temp store, then `sdf verify --decision` on that id, on an id that was not confirmed, and on a retracted id and a superseded id.
- [User start and stop](./user-start.md) reads the README and `docs/index.md` Quickstart, runs `sdf` with no command, checks that `sdf serve` stays the foreground command, checks that the Windows path names `sdf start`, and checks that `sdf start --help` names Windows.
- [Windows daemon](./windows-daemon.md) runs `sdf start`, `sdf status`, the health check, a closed starting console, `sdf stop`, and a foreign pid, on Windows only. A host that is not Windows records the drive as unrun.
