Closes #577

## Summary

The Claude Code `.jsonl` reader now stores assistant `thinking` blocks as `sdf.session.reasoning` logs, the same record Grok reasoning already uses.

```text
Claude Code .jsonl
  assistant content[] 
    type=thinking, thinking=<text>, signature=<ignored>
      trim empty? skip
      else KeepReasoning (secret -> <REDACTED>, cap 16 KB on a UTF-8 boundary)
      store sdf.session.reasoning
        session.id, order, reasoning, dedup_key
  tool_use Write
    path_writes (unchanged)
```

Live serve bookmarks an existing transcript and stores only thinking written after that bookmark. `sdf import-sessions` backfills historical blocks and stays idempotent. Prompt text, assistant text, tool output, and `signature` are not stored.

## Evidence

- **Before:** at `origin/main` `763a172`, the same three-block transcript left `sdf.session.reasoning` at 0 rows (`live reader stored 0 reasoning rows, want 2`). `sdf import-sessions` stored the `path_writes` row and 0 thinking rows. `docs/receiver.md` still said `Claude Code thinking blocks are a follow-up. Their shape was not confirmed on a real transcript for this change.`
- **After:** at `480e591`, `drive-claude-thinking.sh` passed `three-blocks`, `cap-utf8`, `signature`, `live-bookmark`, `import-sessions`, and `docs`. Two reasoning rows for `session-claude-think-a`, order 0 then 1; a 5 s re-read stored nothing new; the over-16 KB block stored 16383 bytes of valid UTF-8 starting with `<REDACTED>`; the signature string was absent; a bookmarked file stored only the appended live block at order 2; a second `sdf import-sessions` left the same two rows; the `Write` in the same transcript still stored `path_writes`. The four docs name keys `type`, `thinking`, and `signature` and no longer say the shape was not confirmed.

## Merge Danger

**Door:** two-way

The reader can stop storing Claude Code thinking without a store migration. Existing `sdf.session.reasoning` rows stay readable.

**Blast Radius:** session reader

A bad transcript line is skipped. Grok reasoning capture is unchanged. The stored text is local session content, capped and secret-checked, and is not shown in `sdf summary` or the UI in this ticket.
