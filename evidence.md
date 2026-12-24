# Fix evidence: ticket 567, review round 1

Fix head: `1632fd0d56b8376702c03222b8194c92d17c47a2` (previous proof head `1a99495`). Files are in this `fix/` folder.

| # | Blocker | Status | File | Line that shows it |
| --- | --- | --- | --- | --- |
| 1 | `internal/store/store.go:807` scored `green` by `sdf verify`: no test fails when `migrateLabels` is removed from `migrate()`. | shown | `blocker1-store-test-without-migrateLabels.txt`, `blocker1-store-test-with-migrateLabels.txt`, `verify.txt` | Without the call (scratch worktree, diff on lines 10-12): line 19 `labels_migrate_test.go:32: session_labels not created`, line 20 `--- FAIL: TestLabelsMigrationIsAdditiveAndIdempotent`, line 24 `exit=1`. With the call (this worktree, unchanged): line 5 `--- PASS: TestLabelsMigrationIsAdditiveAndIdempotent`, line 8 `exit=0`. `verify.txt` line 32: `trust: internal/store/store.go: red` (was `green`), line 11 `decision: active`, line 34 `exit=0`. |
| 2 | Done Criterion 2: default `sdf compare` text showed only `count=2`; the Wilson interval was only in `--json`. | shown | `blocker2-compare-task-repeats.txt` (JSON in `blocker2-compare-task-repeats.json`) | line 24: `ticket-567 with-skill count=2 wilson95_low=0.094531 wilson95_high=0.905469`, under `tasks` (line 23), from `sdf compare --db <temp> --prices bundled`, exit 0 (line 26). Drive `result.txt` was `pass`. Matches the format in `docs/compare.md`. |

How each was run:

- Blocker 1: `CGO_ENABLED=0 go test ./internal/store -run TestLabelsMigrationIsAdditiveAndIdempotent -count=1 -v`, once in a detached scratch worktree at `1632fd0` with the three-line `migrateLabels` call removed from `migrate()` (worktree removed afterwards), once in this worktree. `sdf verify` was the installed `/Users/paulpham157/.sdf/bin/sdf` (`v0.1.1-0.20261218092453-2b86192e77b1`), run after `git reset --soft d1909573b077bfaffa8745692a801ccba88987b4` (merge-base with `origin/main`), with `--decision e2b-ticket-567 --db /Users/paulpham157/.sdf/data/sdf-telemetry.sqlite`, then `git reset --soft 1632fd0d56b8376702c03222b8194c92d17c47a2`. HEAD is `1632fd0` and the tree is clean afterwards.
- Blocker 2: `sdf` built from `1632fd0` with `CGO_ENABLED=0`, driven by `.grok/skills/verify-sdf/scripts/drive-labels-compare.sh compare-task-repeats` in a throwaway `HOME`, with sessions seeded through a throwaway `sdf serve --port 14318`.

- `green.txt` (saved by the coordinator): `exit=0` (line 20).
- `checks.txt` (saved by the coordinator): line 129 `exit=1` from `TestServeHTTPOnlyWritesTheSharedStore`. Line 131 notes it fails on this Mac because a long-running `sdf-serve` holds port 4317. That test is outside this diff.
