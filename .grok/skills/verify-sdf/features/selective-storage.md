# Selective storage

Selective storage is the only storage mode. `sdf serve` keeps prompt and response text, file paths, one shell command per `tool_use_id`, the tail of a failed command, and error text, and stores a secret-shaped token as `<REDACTED>`. `--store-content` and `SDF_STORE_CONTENT` exit 2. `sdf redact --db` applies the same rules to a store an older sdf wrote with raw content.

## Sub-features

- `fresh-grok-session` starts `sdf serve` on a temp `--db` and a free port, posts one hand-written Grok session (prompt with a fake secret-shaped token, `read_file`, `search_replace`, one passing and one failing shell command, the response), and writes every stored row to `store-rows.txt`. The prompt and response are there, the token is `<REDACTED>`, `READ_FILE_OUTPUT_MARKER`, the edit payload and `PASS_OUTPUT_MARKER` are absent, `~/src/main.go` and `FAIL_OUTPUT_TAIL_MARKER` are there, and each shell command appears once.
- `removed-flag` runs `sdf serve --store-content`, `SDF_STORE_CONTENT=all sdf serve` and `sdf-server --store-content`. Each exits 2 with the one line `selective storage is always on`.
- `ingest-commit-ids` posts Claude Bash results with `git_commit_id` inside `tool_parameters` (string and map) and an `sdf.git.commit` hook event. The rows hold `sdf.git_commit_id`, no `tool_parameters` key, and `vcs.ref.head.revision`.
- `redact-raw-store` has the base binary (`VERIFY_SDF_BASE_BIN`, still with `--store-content`) write a raw store, copies it, links one commit with `implements`, then runs `sdf redact` twice on the copy. It checks the `.bak` backup and its backup set, a shrink of at least 80%, equal `sdf summary` tokens and cost, equal `sdf decision audit` linked/unlinked, equal `implements` edges, an unchanged records table after the second run, and `sdf decision link --relation implements` on a SHA known only from telemetry.

- `path-secret` posts one `search_replace` result whose `tool_parameters.file_path` is `/tmp/<fake token>/main.go`. The stored `file_path` is `/tmp/<REDACTED>/main.go` and the token is in no row.
- `path-cap` posts a 3000-byte path and `/tmp/short/main.go`. The long one is stored at 2048 bytes or fewer, the short one unchanged.
- `redact-wal` has the base binary write a raw store and kills it with `SIGKILL`, so the rows sit in `telemetry.sqlite-wal`. `sdf redact` prints a `bytes before` equal to the size of `telemetry.sqlite.bak`, and larger than the main file alone.
- `redact-twice-backup` runs `sdf redact` twice on a raw store. The second run prints `0 of N rows scrubbed`, the `.bak` sha256 and its `READ_FILE_OUTPUT_MARKER` count stay the same, and `sdf rollback --json` lists one set.

## How to get to it (user POV)

- `sdf serve --db PATH --port PORT`, then an agent exports OTLP/HTTP logs to it.
- `sdf serve --store-content` or `SDF_STORE_CONTENT=all` is refused at start.
- `sdf redact --db PATH` on a stopped store prints rows scrubbed and bytes before and after.

## Driving it with drive-selective-storage

Preconditions:

- `$VERIFY_SDF_BIN` is the `sdf` this run built. `removed-flag` also needs `VERIFY_SDF_SERVER_BIN` (`go build -o "$VERIFY_SDF_EVIDENCE/sdf-server" ./cmd/sdf-server`). `redact-raw-store`, `redact-wal` and `redact-twice-backup` also need `VERIFY_SDF_BASE_BIN`, an `sdf` built at a commit that still has `--store-content`: `git worktree add --detach /tmp/sdf-base <base SHA>`, `go build -o "$VERIFY_SDF_EVIDENCE/sdf-base" ./cmd/sdf` there, then `git worktree remove /tmp/sdf-base`.
- `jq`, `python3`, `curl` and `perl` are on `PATH`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-selective-storage.sh <feature>` with a name from Sub-features. It exits 0 only when every check passes. `result.txt` is `pass` or the first failed check.
- **Payloads.** `scripts/drive-selective-otlp.py` prints the OTLP/JSON. Every resource is `sdf.fixture=sample`. The fake token is joined from pieces at run time and never written to the evidence.
- **Files.** `transcript.txt` holds each command, its output and `exit=N`. `store-rows.txt` (and `store-rows-after.txt`) is every stored row decoded. `redact-twice-backup` writes `backup-sets.json`. `redact-raw-store` also writes `summary-before.json`, `summary-after.json`, `audit-before.json`, `audit-after.json` and `backup-sets.json`.

## Gotchas

- Every call runs under `env -i HOME=<temp>`, so `sdf redact` writes its backup set into the temp `~/.sdf/backups`, not the real one. Temp paths show as `$TMP`.
- A local daemon may hold 4317, 4318 and 4320. The drive picks free ports and passes `--port` (and `--grpc-port`, `--no-ui` to `sdf-server`).
- `sdf decision audit` exits 1 while unlinked commits exist. The drive compares the exit code before and after, not against 0.
- The redact seed must come from the base binary. A store the head binary wrote is already selective, so it cannot show the shrink.
