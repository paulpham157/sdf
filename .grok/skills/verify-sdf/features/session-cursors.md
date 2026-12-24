# Session cursors

`sdf serve`, `sdf start` and `sdf-server` store one session-reader cursor per transcript `.jsonl` and Grok `session.sqlite` in the `session_cursors` table (`path`, `size`, `mtime`, `offset`, `rowid`, `order`, WAL stats). On start, a file with no saved cursor is bookmarked at its current end, so history already on disk is not stored, and a block or line appended later is stored on the next poll. A restart loads the saved cursors and skips a file whose size and mtime did not change, without opening it. `sdf import-sessions [--db PATH]` backfills history and moves the cursors, and a second run stores nothing.

## Sub-features

- `serve-bookmark` plants a Claude Code `.jsonl` with two `Write` lines and a three-block `session.sqlite`, starts `sdf serve`, and after two polls reads `path_writes=0 sdf.session.reasoning=0 session_cursors=2`. It appends one `Write` line and one reasoning block, and after the next poll reads `path_writes=1 sdf.session.reasoning=1`. It then runs `sdf import-sessions` on that store and prints the reasoning rows with their `order` (an observation, not a check).
- `server-bookmark` is the same with `sdf-server --no-ui`.
- `restart-skips` runs `serve-bookmark`'s steps, plants a second session while serve runs (read from the start), stops serve, appends a block to that second session, and sets mode 000 on the unchanged `.jsonl` and first `session.sqlite`. The restart stores only the block appended while stopped, logs no `denied`, `skip` or `session files` line, and leaves the cursor rows of the unchanged files byte-identical. A control start after `touch -m` on the mode-000 file logs a `skip` line for it, so the quiet restart is meaningful.
- `import-sessions` plants the same history and runs `sdf import-sessions --db DB` twice: `path_writes=2 sdf.session.reasoning=2 session_cursors=2` after both, with the same row hashes and cursor rows. A `sdf serve` on that store then stores nothing new.
- `cursor-schema` prints `.schema session_cursors` and `PRAGMA table_info` after a first start, and checks the whole `.schema` is byte-identical after a second start. With `VERIFY_SDF_BASE_BIN` set, a base `sdf serve` creates the store first, and the diff against the head schema has only added lines.
- `import-help` checks `sdf import-sessions --help` and `sdf help import-sessions` print the same bytes and `sdf --help` lists the command.

## How to get to it (user POV)

- Run `sdf serve` (or `sdf start`, or `sdf-server`) on a machine with older Claude Code or Grok sessions. Old history is not stored; new writes and reasoning are.
- Restart it. Nothing is re-read.
- To store the old history: `sdf import-sessions [--db PATH]`.

## Driving it with drive-session-cursors

Preconditions:

- `$VERIFY_SDF_BIN` is the `sdf` this run built. `server-bookmark` needs `VERIFY_SDF_SERVER_BIN` (`go build -o "$VERIFY_SDF_EVIDENCE/sdf-server" ./cmd/sdf-server`). `cursor-schema` uses `VERIFY_SDF_BASE_BIN` when set: `git worktree add --detach /tmp/sdf-base <base SHA>`, `go build -o "$VERIFY_SDF_EVIDENCE/sdf-base" ./cmd/sdf` there, then `git worktree remove --force /tmp/sdf-base`.
- `python3`, `curl` and `sqlite3` are on `PATH`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-session-cursors.sh <feature>`. It prints the transcript on stdout, writes it to `$VERIFY_SDF_EVIDENCE/<feature>/transcript.txt`, and exits 0 only when every check passes. `result.txt` is `pass` or the first failed check.
- **Before state.** Run the same feature with `VERIFY_SDF_BIN` and `VERIFY_SDF_SERVER_BIN` pointing at base builds and `VERIFY_SDF_BASE_BIN` unset. A build before the cursors fails with `startup stored 2 historical path_writes, want 0`, `first import exited 2` or `no session_cursors table after the first start`.
- **Fixtures.** The `.jsonl` lines are written by the script. The `session.sqlite` files come from `drive-session-fixture.py` (`three`, `append`).

## Gotchas

- Every call runs under `env -i HOME=<temp>`, so the reader never opens the real `~/.grok` or `~/.claude`. Temp paths show as `$TMP`. Store reads use `sqlite3 -readonly`.
- A `session.sqlite` bookmarked at start numbers its first new block `order=0`, not its position in the session. A later `sdf import-sessions` stores the first historical block also as `order=0`, so one session can hold two `order=0` rows. `serve-bookmark` prints both rows; it does not fail on them.
- `drive-session-reasoning.sh` features that plant files before `sdf serve` starts (`serve-reads-sqlite`, `path-writes-default`, `reasoning-append`) expect the old read-from-start behavior. Since session cursors, start-up bookmarks those files, so those features need the file planted after the start or an `sdf import-sessions` first.
- Mode 000 changes the ctime, not the size or mtime. The reader compares size and mtime, so the file still counts as unchanged.
- The reader polls every 2 seconds. "Nothing stored at start" waits 5 seconds, so at least two polls ran.
