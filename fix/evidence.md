head 486039e8ef26d3636b6d79747c1d19c6dce64db0

Drive: `.grok/skills/verify-sdf/scripts/drive-session-cursors.sh <feature>` on `./sdf` and `./sdf-server` built from this fix head (`make build`), each under `env -i` with a throwaway `HOME` and a throwaway `--db`. Store reads use `sqlite3 -readonly`. All files below live in `fix/`.

## Review blockers

| # | Blocker | Status | File | Line or count that shows it |
|---|---------|--------|------|-----------------------------|
| 1 | Cursor path is covered by `TestBookmarkSnapshotRestorePollSkipsJSONLHistory` in `internal/sessionread/cursor_coverage_test.go` | shown | `fix/green.txt` | lines 3–4 `=== RUN TestBookmarkSnapshotRestorePollSkipsJSONLHistory` / `--- PASS: TestBookmarkSnapshotRestorePollSkipsJSONLHistory (0.02s)`; line 9 `PASS`, `exit=0` |
| 2 | A Grok write after a bookmark and after a restart carries the preceding user `<timestamp>`, not 0 | shown | `fix/02-grok-clock.txt` | line 6 `counts after first start: path_writes=0 sdf.session.reasoning=0 session_cursors=1`; line 24 `grok\|session-grok-clock\|live.go\|1797087600000000000`; line 25 `grok\|session-grok-clock\|second.go\|1797087600000000000`; line 26 `live.go and second.go both stored written_unix_nano=1797087600000000000` |
| 3 | A `session.sqlite` locked at start (`BEGIN EXCLUSIVE`) is retried on later polls and bookmarked at its current end once released without storing historical blocks | shown | `fix/03-locked-retry.txt` | line 6 `counts while locked: path_writes=0 sdf.session.reasoning=0 session_cursors=0`; line 8 `counts after lock release: path_writes=0 sdf.session.reasoning=0 session_cursors=1`; line 12 cursor row `rowid=6`, `order=2` |
| 4 | A live reasoning block after a bookmark gets `order=2` (the count of non-empty historical blocks), and a later `sdf import-sessions` stores historical blocks at orders 0 and 1 without colliding | shown | `fix/04-order.txt` | line 9 `live appended block order=2`; lines 21–23 `grok-cursor-1\|0\|**Plan**`, `grok-cursor-1\|1\|**Check**`, `grok-cursor-1\|2\|**Append**`; line 24 `orders are distinct and complete: 0,1,2 (0=FIRST, 1=SECOND, 2=THIRD)` |

## Original Done Criteria re-driven at fix head

All six original features were re-driven on the fix binary and passed (`exit=0`, `result: pass`):
- `fix/01-serve-bookmark-then-append.txt` (`serve-bookmark`)
- `fix/02-sdf-server-bookmark-then-append.txt` (`server-bookmark`)
- `fix/03-restart-skips.txt` (`restart-skips`)
- `fix/04-import-twice-idempotent.txt` (`import-sessions`)
- `fix/05-cursor-schema.txt` (`cursor-schema`)
- `fix/06-import-help.txt` (`import-help`)

Only Criterion 2's observation changed relative to the original `evidence.md`:

| # | Original criterion | Status | File | What changed at the fix head |
|---|--------------------|--------|------|------------------------------|
| 2 | Starting `sdf serve` / `sdf-server` bookmarks existing files (0 historical rows) and ingests appended writes/reasoning on the next poll | shown | `fix/01-serve-bookmark-then-append.txt`, `fix/02-sdf-server-bookmark-then-append.txt` | The original run observed the appended block stored as `order=0` and colliding with the first historical block after `import-sessions`. At `486039e`, `fix/01-*` line 22 shows `stored with order=2`, and lines 35–37 after `import-sessions` show distinct orders `2`, `0`, `1` (same in `fix/02-*`). |
