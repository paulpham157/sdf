# Antigravity CLI Stop polarity uses `continue` to block exit

- Status: Accepted
- Date: 2026-12-04
- Issue: [#386](https://github.com/paulpham157/sdf/issues/386)
- Implemented: `sdf hook stop --agent agy` and `sdf init agy` (`sdf-agy` Stop handler)

## Context

SDF's `sdf hook stop` reminds an agent once per session to record decisions.
For Claude Code, Codex, Gemini, and several others, the hook prints
`{"decision":"block","reason":"…"}` (or an agent-specific equivalent) to
**refuse** the stop and keep the turn open.

Antigravity CLI (`agy`) documents the opposite polarity on its `Stop`
hook: any decision other than `"continue"` **allows** the stop;
`{"decision":"continue","reason":"…"}` re-enters the loop and surfaces
`reason` as a system message. Emitting SDF's usual `"block"` would
silently allow exit and never deliver the reminder.

## Decision

`sdf hook stop --agent agy` (and aliases that resolve to that agent) uses
agy's polarity: block-exit output is `continue` + `reason`. Do not reuse
the Gemini/`block` writer. Gate on `continuationActive == false` (missing
counts as false). Install from `sdf init agy --write` into the `sdf-agy`
named bundle in `~/.gemini/config/hooks.json`.

## Consequences

- A shared “print block JSON” helper must stay agent-specific for agy.
- Docs and tests must show `continue`, or a future “fix” will break the
  reminder while looking correct for Gemini.
- Upstream hook schema changes should re-check this ADR before changing
  the branch.
