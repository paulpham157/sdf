# Session labels, compare and reverts

`sdf label` stores a short set of analysis tags on a session that is already in the store. `sdf compare` groups labelled sessions by variant, by task and variant, and by parent run, with computed cost, merge outcome and a 95% Wilson interval of `gate=pass`. `sdf reverts --repo PATH` reads git history of commits that carry an `SDF-Session:` trailer and flags a commit reverted within 30 days. The full text is `docs/compare.md`.

## Sub-features

- `label-cap` rejects a 65-character `--variant` with exit 1 and a stderr line naming `variant` and `64`, rejects an unknown session with exit 1 and `unknown reference`, accepts a 64-character value with no output, and the store dump holds the 64-character value and not the 65-character one.
- `label-no-content` runs `sdf label --prompt SECRET-PROMPT-TEXT-ticket-567 --tool SECRET-TOOL-TEXT-ticket-567`, which exits 2 with `unrecognized arguments`. After a valid label, `store-dump.txt` (every table) holds `baseline` and `abc123` and neither secret string.
- `compare-variants` labels two sessions `baseline` and `with-skill`. Text and `--json` show both, each with 1 session, `cost_usd` `0.011988` and `merge_outcome` `unknown`.
- `compare-task-repeats` labels two trials of `ticket-567` (one `gate=pass`, one `gate=fail`). Default text shows `ticket-567 with-skill count=2` and the Wilson bounds rounded to 6 decimal places (`wilson95_low=0.094531`, `wilson95_high=0.905469`). The JSON task row has `count` 2 and a Wilson interval around 1/2.
- `compare-parent-run` labels two sessions `--parent-run run-567` and a third `run-other`. `run-567` shows 2 sessions at `0.023976`, `run-other` 1 session at `0.011988`.
- `reverts-flagged` builds a temp git repo with two commits carrying `SDF-Session:` trailers and reverts one. `sdf reverts --json` shows `reverted: true, within_30_days: true` for that commit and `false, false` for the other.
- `labels-docs` greps `docs/compare.md`, the `CHANGELOG.md` `[Unreleased]` bullet, and the `mkdocs.yml` nav line, and checks `sdf --help` lists `label`, `compare` and `reverts`. It does not run `mkdocs build --strict`.

## How to get to it (user POV)

- Sessions reach the store through `sdf serve` (or the daemon) while an agent runs.
- `sdf label --session ID --variant TEXT ...` tags one session. Success prints nothing.
- `sdf compare [--json] [--prices bundled]` prints the groups. `sdf reverts --repo PATH [--json]` reads that repo's history.

## Driving it with drive-labels-compare

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built, and `$VERIFY_SDF_EVIDENCE` exists.
- `curl`, `jq`, `git` and `sqlite3` are on `PATH`.
- Port 14318 is free, or `VERIFY_SDF_PORT` names a free port. A real daemon may hold 4318; do not use it.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-labels-compare.sh <feature>` with a name from Sub-features. It exits 0 only when every check passes. `result.txt` is `pass`, or the first failed check.
- **Seeding.** The drive starts `sdf serve --port $VERIFY_SDF_PORT --db <temp>/telemetry.sqlite` under `env -i HOME=<temp>`, POSTs `internal/check/testdata/cases/priced-session.json` to `/v1/logs` once per session id (the string `priced-session` replaced), then stops that server. `serve.log` has one `POST ... -> 200` line per session.
- **Commands.** `command.txt` lists every argv in order, including the `sdf serve` line. `exit-code.txt` has one status per `sdf` call. `stdout.txt` and `stderr.txt` hold each command under a `$ sdf ...` line, followed by `exit N`.
- **State.** `compare.json`, `reverts.json`, `store-dump.txt` and `git-log.txt` hold the state the feature checked.

## Gotchas

- The priced session costs `0.011988` with `--prices bundled`. Without `--prices bundled`, a cached price table in the temp home could change the number; the drive always passes it.
- `sdf serve` drops prompt and tool text by default, so the secret strings can only reach the store through the `sdf label` argv. That is the path `label-no-content` closes.
- Git runs with `GIT_CONFIG_GLOBAL=/dev/null` and the temp `HOME`, so the real `~/.gitconfig` is never read.
- Paths in the evidence point into a temp home that the drive deletes on exit.
