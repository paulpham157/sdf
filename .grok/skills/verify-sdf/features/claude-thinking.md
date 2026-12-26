# Claude Code thinking

`sdf serve` reads local Claude Code `.jsonl` transcripts under `~/.claude/projects/` and stores each non-empty assistant `thinking` block as one `sdf.session.reasoning` log. Confirmed blocks use keys `type`, `thinking`, and `signature`. The stored row carries `session.id`, the block order among non-empty thinking blocks, and a `reasoning` attribute capped at 16 KB on a UTF-8 boundary. A secret-shaped token is stored as `<REDACTED>`. `signature` is not stored. Empty or whitespace-only `thinking` values are skipped. A re-read stores nothing twice. Live reading follows the session-reader cursor: a file bookmarked at start stores only thinking written after the bookmark. `sdf import-sessions` backfills historical Claude Code thinking and stays idempotent. A tool write in the same transcript still records its `path_writes` row. Prompt text, assistant text, and tool output are not stored.

## Sub-features

- `three-blocks` starts `sdf serve`, then plants a transcript with three `thinking` blocks (the middle one empty) plus a `Write` line. After the next polls the store holds two `sdf.session.reasoning` rows for `session-claude-think-a`, order 0 then 1, and one `path_writes` row for `claude-think-write.go`. A second wait of 5 s stores no new reasoning rows. The store blob does not contain the prompt, assistant text, tool output, or signature.
- `cap-utf8` plants one `thinking` value that starts with a fake `sk-` token, then enough ASCII that the 16 KB cap falls inside a euro sign. The stored text is at most 16384 bytes, valid UTF-8, starts with `<REDACTED>`, and contains neither the token nor `€` nor `TAIL`.
- `signature` plants one non-empty `thinking` block whose `signature` is `claude-thinking-signature-must-not-be-stored`. The stored row keeps the thinking text and the store blob does not contain that signature.
- `live-bookmark` plants a historical transcript before `sdf serve` starts. After two polls the store holds no historical thinking and no historical path write. A `thinking` block appended after the bookmark is stored, and the historical texts are not.
- `import-sessions` plants the three-block transcript and runs `sdf import-sessions --db DB` twice. The first run stores two reasoning rows and the path write. The second run stores no duplicate reasoning rows.
- `docs` reads `docs/receiver.md`, `docs/agents.md`, `docs/summary.md`, and `CHANGELOG.md` `[Unreleased]`. Each file says Claude Code thinking is stored, names keys `type`, `thinking`, and `signature`, and does not say the shape was not confirmed.

## How to get to it (user POV)

- Run `sdf serve` (or `sdf start`, or `sdf-server`) while Claude Code works on the same machine. Nothing needs to be turned on.
- To store thinking already on disk: `sdf import-sessions [--db PATH]`.
- Rows are logs named `sdf.session.reasoning` in the store, and rows in the `path_writes` table.

## Driving it with drive-claude-thinking

Preconditions:

- `$VERIFY_SDF_BIN` is the `sdf` this run built.
- `python3`, `curl`, and `sqlite3` are on `PATH`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-claude-thinking.sh <feature>` with a name from Sub-features. It prints the transcript on stdout, writes it to `$VERIFY_SDF_EVIDENCE/<feature>/transcript.txt`, and exits 0 only when every check passes. `result.txt` is `pass` or the first failed check.
- **Before state.** Run the same feature with `VERIFY_SDF_BIN` pointing at a base build. A build before this ticket stores no Claude Code thinking rows.
- **Fixtures.** `scripts/drive-claude-thinking-fixture.py` writes the `.jsonl` lines. The fake token is joined from pieces at run time and never written to the evidence.

## Gotchas

- Every call runs under `env -i HOME=<temp>`, so the reader never opens the real `~/.claude`. Temp paths show as `$TMP`. Store reads use `sqlite3 -readonly`.
- A file planted before `sdf serve` starts is bookmarked at its current end. `three-blocks`, `cap-utf8`, and `signature` plant after the start so the live reader stores those blocks. `live-bookmark` plants before the start.
- The reader polls every 2 seconds. "No new rows" waits 5 seconds, so at least two more polls ran.
- `docs` reads the repository files. It does not start `sdf serve`.
