# Ticket 474: Does summary-escape fail when behavior is removed

Recorded 2026-12-10. Measured tree is `origin/main` at `fdb2f1a386f809dd736bc3cff6e455d1ea607b8c`. Temporary worktree `/tmp/sdf-474-measure` at detached HEAD. Each edit was made in that worktree, then `git checkout -- .github/actions/sdf-verify/verify.sh` discarded it. `git status --short` after each discard was empty. The worktree was removed. This tree does not keep any broken writer file.

The slice is `tests/action/summary_escape.sh`. `TestSummaryEscape` in `tests/action/action_test.go` only execs that script. One script run is one result. Did not run `go test`. Did not run `make test`.

Command, in the temporary worktree.

```bash
bash tests/action/summary_escape.sh
```

The unmodified tree prints `summary_escape: ok`. stderr is empty. Exit code 0.

## Dropping the FAIL summary section

In `.github/actions/sdf-verify/verify.sh`, the block that writes `## sdf verify:` and the verdict table to `GITHUB_STEP_SUMMARY` was wrapped in `if false`. `bash -n` exits 0. `verify.sh` still exits 1. The script passes the exit code 1 check. The `fail` function prints `no FAIL heading` and exits 1.

## Dropping the code span around detail

The reason detail cell no longer goes through `cell`. Detail is processed with `gsub` to replace `|`, CR, and LF with spaces, then printed raw without backticks. The FAIL heading, hash, commit, two reason codes, and detail text remain. `line one` and `line two` stay on one row. `inert` prints `pull request text outside a code span in the summary` because pull-request-controlled text is outside a span. `bash -n` exits 0. The script exits 1.

## Dropping the code span around the base error

`finish` prints the error message with `"$2"`, without `md_code`. The FAIL branch does not hit this spot, because `finish` is called with no message. With base `x<img/src=y>@paulpham157`, `verify.sh` still exits 3. The summary still has `## sdf verify: ERROR` and that base name. `inert` fails on the ERROR summary. `bash -n` exits 0. The script exits 1. The 1 is `exit 1` from the `fail` function. The 3 is still the exit code of `verify.sh`, and the script already checked 3 before reaching `inert`.

## Results

```
baseline: 0
claim-fail-heading: 1
claim-inert-span: 1
claim-bad-base: 1
task-layer: unchanged
```

Task files, `sdf-task:` label rules, and the verify workflow were not edited. No assertions were removed from the acceptance script. No new task shapes were added.
