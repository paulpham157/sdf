# sdf UI verification map

This directory is the maintained source for verifying the user-facing Sessions page and the recall review on it. Read the index before driving the app, then use the matching feature file as the recipe.

## Baseline preconditions

- Launch follows `.grok/skills/verify-sdf-ui/SKILL.md`. The UI URL is the single line in `$VERIFY_SDF_UI_EVIDENCE/url.txt`.
- The database and the review file live under `$VERIFY_SDF_UI_EVIDENCE/home`. That home is not the real home directory.
- The seed is 25 sessions named `sess-00` through `sess-24`. `sess-24` is newest. The first page is `sess-24` through `sess-05`. `sess-04` is the first session of the next page.
- The review file uses schema `sdf.decision.recall.review/v1`. `sess-24` is on the first page. `sess-04` is off it.
- Run `drive-recall-ui.sh doctor` and require a live pid on the UI port.
- Never drive an `sdf-server` this run did not start. Never bind 4317, 4318, or 4320.

## Driving conventions

- Start every recipe from the baseline state unless its preconditions say otherwise.
- Prefer the accessible names `Sessions`, `Previous`, `Next`, `accept`, `override`, and `reject`.
- Treat every command as literal.
- Run browser actions through BrowserOS neo `run`, using the filled `drive-sessions.js` that `drive-recall-ui.sh script` prints. The script signs in first.
- Run HTTP actions through `drive-recall-ui.sh http` and `drive-recall-ui.sh after`.
- Do not remove proof artifacts during cleanup.

## Proof and skip reporting

- Capture the user action and the resulting state, not only the final screen.
- UI proof includes a screenshot before the click and one after it.
- HTTP proof includes the request URL and the response body.
- A saved choice includes the review file before and after, and `GET /api/decisions` before and after.
- Report an unreachable path with the attempted command and the unmet precondition.
- Do not report a skipped entry point as verified through a different path.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph describing the user-visible behavior. It then uses exactly four H2 sections in this order.

1. `Sub-features` lists short IDs with one line for each behavior.
2. `How to get to it (user POV)` lists every user entry point.
3. `Driving it with BrowserOS neo` starts with `Preconditions:` and uses labeled bullets that pair each user action with an exact command and observable result.
4. `Gotchas` lists traps that can waste or invalidate a verification run.

## Features

- [Session pages](./session-page.md) covers one page of 20 sessions, the total, and the next page.
- [Recall review](./recall-review.md) covers pending labels on the current page and saving one choice.
