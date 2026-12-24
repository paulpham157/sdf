# Session reasoning

Session reading is always on. `sdf serve`, `sdf start` and `sdf-server` read local Claude Code and Grok Build transcripts for `path_writes`, and Grok `session.sqlite` files under `~/.grok/agent-host/sessions/<id>/` for reasoning. Each non-empty `reasoning` block is one `sdf.session.reasoning` log with `session.id`, `order` and a `reasoning` attribute capped at 16 KB, with a secret-shaped token stored as `<REDACTED>`. A bad `session.sqlite` is skipped with one log line. `sdf ingest-session --path DIR` reads a copied folder. `--read-sessions`, `SDF_READ_SESSIONS` and `read_sessions` in `serve.json` print one deprecation line and change nothing.

## Sub-features

- `serve-reads-sqlite` plants a `session.sqlite` with three reasoning blocks (the middle one empty) between non-JSON values and a user message, starts `sdf serve` with no option, and reads the rows: two rows for that `session.id`, `order` 0 then 1, `dedup_key` set. The records table is unchanged after two more polls and after a restarted serve.
- `reasoning-cap` plants one block of more than 16 KB that starts with a fake token. The stored text is 16384 bytes, starts with `<REDACTED>`, and the token is in neither `telemetry.sqlite` nor its WAL.
- `reasoning-utf8` plants one block of 16383 ASCII bytes then `€TAIL`, so the 16384-byte cap falls inside the euro sign. `sdf ingest-session --path` on a copy and `sdf serve` each store one row. `utf8-ingest.txt` and `utf8-serve.txt` give the stored byte length (at most 16384), whether `attributes_json` is valid UTF-8, whether the text holds U+FFFD (it must not), and the hex of the last 6 bytes.
- `reasoning-whitespace` plants a block of only spaces, a tab and a newline, then a real block. After two more polls one row is stored, the real block.
- `reasoning-retry` starts `sdf serve`, adds a SQLite trigger that aborts every `sdf.session.reasoning` insert, then plants the three-block fixture. Over two polls nothing is stored and the serve log names the refused insert. After the trigger is dropped, the same process stores both rows, so the reader did not move past rows it failed to store.
- `bad-sqlite` plants a good session next to a truncated, an unknown-shape and a locked `session.sqlite` (another process holds `BEGIN EXCLUSIVE`). Over three polls each bad file gets one `skip` line, the good session is stored, and `/health` and `POST /v1/logs` still answer 200.
- `ingest-session` runs `sdf ingest-session --path DIR --db DB` twice on a folder outside `HOME`. Run 1 stores the same `session.id`, `order`, `dedup_key` and text as `sdf serve` stores from that folder. Run 2 leaves the records table unchanged.
- `reasoning-selective` plants reasoning for `grok-selective-drive-1` and posts the `drive-selective-otlp.py grok-session` payload for that same session. Reasoning stays. `read_file` output, the edit payload and passing output are dropped. The prompt stays with `<REDACTED>`.
- `path-writes-default` writes one Claude Code `Write` and one Grok `search_replace` transcript line and starts `sdf serve` with no option. `path_writes` holds one row for each, and no transcript text is in the store.
- `read-sessions-deprecated` runs `sdf serve --read-sessions=0`, `SDF_READ_SESSIONS=0 sdf serve`, `sdf start` with `"read_sessions": false` in a temp `serve.json`, and `sdf-server --read-sessions=0`. Each prints one deprecation line and stores two reasoning rows. The `sdf-server` line starts with `sdf-server:` (`sdf-server.txt`, rows in `reasoning-sdf-server.txt`). `sdf serve --help`, `sdf start --help` and `sdf-server --help` do not name the option.
- `reasoning-append` plants a three-block session in rollback-journal mode and one in WAL mode that another process keeps open, so its WAL is not checkpointed. After the first poll and two unchanged polls, four rows are stored. A block added to the first `session.sqlite`, then a block added only to the second session's `session.sqlite-wal`, are each stored as `order=2` by the same serve. `stat-before.txt` and `stat-after.txt` show that the second session's main file kept its size and mtime.
- `idle-cpu` is not a sub-feature of this script. `drive-idle-cpu.sh <label>` clones a real sessions tree (`session.sqlite`, `-wal`, `meta.json` per folder, with `cp -c`) into a temp `HOME`, runs `sdf-server --no-ui` from `VERIFY_SDF_IDLE_BIN`, waits until the reasoning row count is above 0 and unchanged for six checks 5 s apart, then samples `ps -o %cpu=` every 5 s for 60 s and computes the average from `ps -o time=`. Output is `idle-cpu-<label>/`. Run it once with a base `sdf-server` and once with head.
- `base-before` runs the base binary: `sdf serve --help` (`before-serve-help.txt`), `sdf ingest-session` (`before-ingest-session.txt`, an unrecognized command), and `sdf serve` on the three-block fixture (`before-serve-reasoning.txt`, no reasoning row).

## How to get to it (user POV)

- Run `sdf serve` (or `sdf start`, or `sdf-server`) while Grok Build or Claude Code works on the same machine. Nothing needs to be turned on.
- After copying a sandbox's session folder to the Mac: `sdf ingest-session --path DIR [--db PATH]`.
- Rows are logs named `sdf.session.reasoning` in the store, and rows in the `path_writes` table.

## Driving it with drive-session-reasoning

Preconditions:

- `$VERIFY_SDF_BIN` is the `sdf` this run built. `read-sessions-deprecated` also needs `VERIFY_SDF_SERVER_BIN` (`go build -o "$VERIFY_SDF_EVIDENCE/sdf-server" ./cmd/sdf-server`). `base-before` needs `VERIFY_SDF_BASE_BIN`, an `sdf` built at the commit before session reading was always on: `git worktree add --detach /tmp/sdf-base <base SHA>`, `go build -o "$VERIFY_SDF_EVIDENCE/sdf-base" ./cmd/sdf` there, then `git worktree remove /tmp/sdf-base`.
- `python3` and `curl` are on `PATH`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-session-reasoning.sh <feature>` with a name from Sub-features. It exits 0 only when every check passes. `result.txt` is `pass` or the first failed check.
- **Fixtures.** `scripts/drive-session-fixture.py` writes the session folder with Python `sqlite3`: tables `ItemTable` and `cursorDiskKV` (`key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB`), keys `agentKv:blob:<hex>`, and `meta.json` with `sessionId`. The fake token is joined from pieces at run time and never written to the evidence.
- **Files.** `transcript.txt` holds each command, its output, the serve log and `exit=N`. `reasoning*.txt` is one line per `sdf.session.reasoning` row. `serve*.txt` and `sdf-server.txt` are that process's stdout and stderr. `store-rows.txt` is every stored row decoded. `path-writes.txt` is every `path_writes` row.

## Gotchas

- Every call runs under `env -i HOME=<temp>`, so the reader never opens the real `~/.grok` or `~/.claude`, and no real reasoning text lands in the evidence. Temp paths show as `$TMP`.
- A local daemon may hold 4317, 4318 and 4320. The drive picks free ports and passes `--port` (and `--grpc-port`, `--no-ui` to `sdf-server`).
- Foreground `sdf serve` does not read `serve.json`. The `read_sessions` case uses `sdf start` and `sdf stop` under the temp `HOME`, so its daemon, pid file and logs are in the temp home. The deprecation line is on `sdf start` stderr, not in `sdf.log`.
- The reader polls every 2 seconds. "No new rows" waits 5 seconds, so at least two more polls ran.
- To show a before state for a feature, run the same drive with `VERIFY_SDF_BIN` (and `VERIFY_SDF_SERVER_BIN`) pointing at an older build and a separate `VERIFY_SDF_EVIDENCE`. It exits 1 there, and `result.txt` names the check the old build failed.
- Each real Grok session has `session.sqlite-wal` and `-shm`, and a read-only SQLite open of a WAL file can write `-shm`. Do not point `sdf-server` at the real `~/.grok` for `idle-cpu`. Use the clone. The user's own daemon may be running on the real tree. Leave it alone; its load is background noise for both runs.
- `reasoning-retry` writes the trigger into the running serve's store from a second connection. Only `sdf.session.reasoning` inserts are refused, so `/health` and the store stay usable.
- The top-level `sdf --help` usage line does not name `ingest-session`; its command list does.
