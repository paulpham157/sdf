# Recall export trial, ticket 284

Recorded 2026-12-10. Trial run on this machine only. Did not edit the worktree, commit, push, or call the judge.

Command source: worktree `/Users/paulpham157/orca/workspaces/sdf-core/research-decision-human`, HEAD `2884fd3`. Ran `git fetch origin`. `origin/main` at fetch time was `e44b91c`. `cmd/sdf-recall` and `docs/recall.md` do not differ between HEAD and `origin/main`.

## Command

```bash
go run ./cmd/sdf-recall --export-sessions /tmp/sdf-recall-trial-284 --db /Users/paulpham157/.sdf/data/sdf-telemetry.sqlite --limit 50
```

Did not pass `--content`. Did not run `--propose-sessions`. Did not run `--score-review`. The export directory did not exist before the command; the tool created it with mode `0700`.

Exit code: **0**. stderr is empty.

## Export results

Number of session files (`session-*.json`): **21**. The manifest lists the same 21 sessions. The `content` flag in the manifest: **false**.

The command limit is 50. The store has 21 distinct `session_id` values, so the directory has 21 session files.

The export directory is under `/tmp` (`/tmp/sdf-recall-trial-284`). This directory is not committed. Nothing in `~/.sdf` was deleted.

## SQL counts (read-only)

Database: `/Users/paulpham157/.sdf/data/sdf-telemetry.sqlite`, opened with `mode=ro`. Did not read the `body` column.

| Query | Count |
| --- | --- |
| `SELECT COUNT(*) FROM records` | 9226 |
| `SELECT COUNT(DISTINCT session_id) FROM records` | 21 |
| `SELECT COUNT(*) FROM records WHERE body IS NOT NULL AND length(body) > 0` | 0 |

## Abstain rule

`docs/recall.md`, Real sessions section: the model must abstain when a case has no body. A decision statement must be an exact span inside a turn's body.

In this trial, the `content` flag is false and the count of non-empty bodies in the store is 0, so the exported cases have no body. The judge must abstain.

## Sandbox trial, 2026-12-10

Coordinator worktree: `/Users/paulpham157/orca/workspaces/sdf-core/e2b-284-recall-trial`. After `git fetch origin`, HEAD and `origin/main` are both `e44b91c08d02dced96437f072f8308b865ff3ced`. The guest was seeded from that commit, not from the `/Users/paulpham157/Downloads/softwaredecisionfabric/sdf-core` checkout.

A worker in the guest only read `docs/recall.md` and the harness. No file edits, no commits. Branch `e2b-worker/recall-docs` fetched back at that exact SHA. `git diff HEAD...e2b/e2b-worker/recall-docs` is empty. Scanning for `sk-`, `ghp_`, `CLOUDFLARE_API_TOKEN=` found nothing. `git merge --ff-only` reported already up to date. Did not rerun tests because the tree did not change.

The worker confirmed:

- The export command without `--content` is in `docs/recall.md` under Real sessions, line 473, and `exportSessions` in `internal/decision/recall/live/sessions.go`. Bodies are omitted unless `--content` is passed.
- The judge must abstain when there is no body. `SystemPrompt` and `validateProposal` in `internal/decision/recall/corpus/propose.go` return the error `a redacted session must abstain` if `content` is false and the proposal does not abstain. `TestProposeReviewAndScore` in `corpus_test.go` expects that proposal to be invalid.

### Command on this machine

```bash
go run ./cmd/sdf-recall --export-sessions <temp dir under /tmp> --db /Users/paulpham157/.sdf/data/sdf-telemetry.sqlite --limit 50
```

Did not pass `--content`. Did not run `--propose-sessions`, `--score-review`, or the judge. The database did not leave the machine. Did not print any body, prompt, or token.

Exit code: **0**. stderr is empty. The export directory was removed after counting. Default stdout contains markdown and the manifest JSON (file names and session ids, no body). Stdout was written to a file and then deleted, not printed.

### Results, at export time

Number of files: **25** (24 `session-*.json` files plus `manifest.json`). The manifest lists **24** sessions. `content` flag: **false**.

| Query | Count |
| --- | --- |
| `SELECT COUNT(*) FROM records` | 10156 |
| `SELECT COUNT(DISTINCT session_id) FROM records WHERE session_id IS NOT NULL AND session_id != ''` | 24 |
| `SELECT COUNT(*) FROM records WHERE body IS NOT NULL AND body != ''` | 0 |

The command limit is 50. The store had 24 `session_id` values at that time, so the directory had 24 session files.

A few minutes later, the store was still receiving telemetry. Recounting with `COUNT` only: 10215 records, `COUNT(DISTINCT session_id)` is 24, `length(body) > 0` is 0. Did not read the `body` column.

The `content` flag is false and there are no non-empty bodies, so the judge must abstain. Did not call the judge this time.

Sandbox `ibjq9u5q5e3nxu0gnb7ix` was deleted. `e2b sandbox list` no longer shows this id.
